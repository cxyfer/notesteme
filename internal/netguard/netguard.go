// Package netguard 定義對外 HTTP 請求的注入點（ADR-0014、ADR-0015）。
//
// netguard 自己解析 DNS、檢查 IP，只把通過檢查的 Target 交給注入的 Dialer。
// 測試把 Resolver 與 Dialer 換成 fakenet，真實的檢查路徑不變，只有最後一跳被替換。
//
// IP 政策在 dial 階段檢查實際要連線的 IP：擋下 loopback、私有網段、link-local、CGNAT、
// unspecified、multicast 與雲端 metadata 位址；allowlist 可以開放前面的網段，但不能開放 metadata。
package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"time"
)

// Resolver 解析主機名稱。*net.Resolver 本身就符合這個介面。
type Resolver interface {
	// LookupNetIP 查詢 host 的 IP。network 為 "ip"、"ip4" 或 "ip6"。
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Target 是通過檢查、準備連線的目標。
type Target struct {
	Network string     // "tcp"
	Host    string     // 原本的主機名稱（供 SNI、記錄使用）；IP 字面值時等於 IP 字串
	IP      netip.Addr // 實際要連的 IP
	Port    uint16
}

// Addr 回傳 "ip:port" 形式的位址。
func (t Target) Addr() string {
	return net.JoinHostPort(t.IP.String(), strconv.Itoa(int(t.Port)))
}

// Dialer 對 Target 建立連線。
type Dialer interface {
	Dial(ctx context.Context, t Target) (net.Conn, error)
}

// Deps 是 netguard 需要的外部依賴，由 app.Env 注入。Resolver 與 Dialer 都必須提供。
type Deps struct {
	Resolver Resolver
	Dialer   Dialer
	// RootCAs 為 TLS 驗證用的根憑證；nil 代表使用系統的根憑證。
	RootCAs *x509.CertPool
	// AllowPrivate 是設定檔 network.allow_private 解析後的結果（GRD-R3，預設為空）：
	// 明確允許的網段與主機名稱，例如自架的 RSSHub、NAS。雲端 metadata 位址永遠不會被它開放（ADR-0014）。
	AllowPrivate Allowlist
	// Allowlist 是額外允許的網段，與 AllowPrivate.Prefixes 合併使用；保留給只需要網段的呼叫端。
	Allowlist []netip.Prefix
	// RequirePrivateForHTTP 為 true 時，明文 http:// 請求於實際撥接 IP 層強制要求
	// 目的 IP 屬私網／loopback／link-local（非 metadata）且命中 AllowPrivate（帶憑證連線使用）。
	RequirePrivateForHTTP bool
}

// mergedAllowlist 把 AllowPrivate 與舊的 Allowlist 網段合併成一份（複製，不共用底層陣列）。
// Transport 與 CheckURL 用同一份，兩邊的判斷才一致。
func (d Deps) mergedAllowlist() Allowlist {
	return Allowlist{
		Prefixes: append(slices.Clone(d.AllowPrivate.Prefixes), d.Allowlist...),
		Hosts:    slices.Clone(d.AllowPrivate.Hosts),
	}
}

// ErrBlockedAddress 表示目的 IP 被 IP 政策擋下（ADR-0014）。
// 轉址的每一跳都經過同一個 dial，所以轉址到內網位址也會得到這個錯誤；用 errors.Is 判斷。
var ErrBlockedAddress = errors.New("netguard: 目的位址被封鎖")

// dialTimeout 是每次連線嘗試的逾時。
const dialTimeout = 10 * time.Second

// 連線建立之後各階段的逾時（GRD-R5）。整體逾時與大小由呼叫端依用途設定，
// 但這兩個階段沒有上限時，惡意伺服器可以停在 TLS 握手或不送回應標頭，一直佔住連線。
const (
	tlsHandshakeTimeout   = 10 * time.Second // 與連線逾時一致
	responseHeaderTimeout = 30 * time.Second // 送出請求後等待回應標頭；不含 body，大檔下載不受影響
)

// metadataAddrs 是雲端 metadata 服務的位址，任何情況都不允許連線（含 allowlist）。
var metadataAddrs = []netip.Addr{
	netip.MustParseAddr("169.254.169.254"), // AWS、GCP、Azure 等
	netip.MustParseAddr("fd00:ec2::254"),   // AWS IPv6
	netip.MustParseAddr("100.100.100.200"), // Alibaba Cloud
	netip.MustParseAddr("168.63.129.16"),   // Azure WireServer（VM agent 與 metadata 的通道）
}

// blockedPrefixes 是 netip.Addr 的 IsLoopback、IsPrivate、IsLinkLocal 等判斷沒有涵蓋的保留網段。
var blockedPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // 「本網路」
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT（RFC 6598）
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF 協定保留（RFC 6890）
	netip.MustParsePrefix("192.0.2.0/24"),    // 文件用 TEST-NET-1
	netip.MustParsePrefix("198.18.0.0/15"),   // 網路效能測試（RFC 2544）
	netip.MustParsePrefix("198.51.100.0/24"), // 文件用 TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // 文件用 TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),     // 保留（含廣播位址）
	netip.MustParsePrefix("fec0::/10"),       // site-local（已棄用）
	netip.MustParsePrefix("::/96"),           // IPv4-compatible（已棄用）
	netip.MustParsePrefix("2001:db8::/32"),   // 文件用
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local-use NAT64（RFC 8215）：只用在內部網路，內嵌 IPv4 的位置隨前綴長度而定，整段擋下
	netip.MustParsePrefix("::ffff:0:0:0/96"), // IPv4-translated（SIIT，RFC 2765）；IPv4-mapped（::ffff:0:0/96）由 Unmap 還原後檢查
	netip.MustParsePrefix("100::/64"),        // discard-only（RFC 6666）
}

// 內嵌 IPv4 位址的 IPv6 轉換前綴；內嵌的 IPv4 要依同一套政策檢查，否則可用它們繞過 IPv4 的封鎖。
var (
	nat64       = netip.MustParsePrefix("64:ff9b::/96") // NAT64（RFC 6052）
	sixto4      = netip.MustParsePrefix("2002::/16")    // 6to4（RFC 3056）：IPv4 在第 2–5 byte
	teredo      = netip.MustParsePrefix("2001::/32")    // Teredo（RFC 4380）：server 在第 4–7 byte，client 在最後 4 byte 且反相
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// isPrivateForHTTP 回報 ip 是否屬允許明文 http:// 傳送憑證的私有／本機網段（排除公網、multicast、unspecified）。
func isPrivateForHTTP(ip netip.Addr) bool {
	if ip.IsUnspecified() || ip.IsMulticast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnatPrefix.Contains(ip)
}

// AllowPrivateHTTP 檢查帶憑證的明文 http:// 目的 IP 是否同時為私網／本機（非 metadata）且命中 allowlist。
func AllowPrivateHTTP(host string, ip netip.Addr, allow Allowlist) error {
	return checkPrivateHTTP(host, ip, allow)
}

// checkPrivateHTTP 在撥接層強制帶憑證的 http:// 連線同時滿足：
//  1. 目的 IP 非雲端 metadata 位址，且屬私網／loopback／link-local；
//  2. 命中設定檔 allow_private（IP 網段或主機名稱）。
func checkPrivateHTTP(host string, ip netip.Addr, allow Allowlist) error {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return fmt.Errorf("%w: 無效的位址", ErrBlockedAddress)
	}
	if nat64.Contains(ip) {
		b := ip.As16()
		return checkPrivateHTTP(host, netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), allow)
	}
	if sixto4.Contains(ip) {
		b := ip.As16()
		return checkPrivateHTTP(host, netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), allow)
	}
	if teredo.Contains(ip) {
		b := ip.As16()
		if err := checkPrivateHTTP(host, netip.AddrFrom4([4]byte{b[4], b[5], b[6], b[7]}), allow); err != nil {
			return err
		}
		return checkPrivateHTTP(host, netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}), allow)
	}
	if slices.Contains(metadataAddrs, ip) {
		return fmt.Errorf("%w: %s 是雲端 metadata 位址", ErrBlockedAddress, ip)
	}
	if !isPrivateForHTTP(ip) {
		return fmt.Errorf("%w: %s 非私有或本機位址，不允許以 http 傳送憑證", ErrBlockedAddress, ip)
	}
	if !allow.containsIP(ip) && !allow.containsHost(host) {
		return fmt.Errorf("%w: %s 未列於 allow_private", ErrBlockedAddress, ip)
	}
	return nil
}

// checkIP 依政策檢查要連線的 IP；被擋下時回傳包含 ErrBlockedAddress 的錯誤。
// host 是網址中的主機名稱（IP 字面值時為 IP 字串）。
// 擋下：loopback、RFC 1918 私有網段與 fc00::/7、link-local（169.254.0.0/16、fe80::/10）、
// CGNAT、unspecified、multicast、保留網段與雲端 metadata 位址。
// 判斷順序：
//  1. metadata 位址一律擋下，不受 allowlist 影響。
//  2. IP 在 allowlist 的網段內就放行。
//  3. host 在 allowlist 的主機名稱內就放行。
//  4. 其餘套用預設規則。
func checkIP(host string, ip netip.Addr, allow Allowlist) error {
	ip = ip.Unmap().WithZone("")
	if !ip.IsValid() {
		return fmt.Errorf("%w: 無效的位址", ErrBlockedAddress)
	}
	if nat64.Contains(ip) {
		b := ip.As16()
		// 內嵌的 IPv4 被擋下，這個 NAT64 位址就也被擋下。
		return checkIP(host, netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), allow)
	}
	if sixto4.Contains(ip) {
		b := ip.As16()
		return checkIP(host, netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), allow)
	}
	if teredo.Contains(ip) {
		b := ip.As16()
		// server 與 client 任一個被擋下，這個 Teredo 位址就被擋下。
		if err := checkIP(host, netip.AddrFrom4([4]byte{b[4], b[5], b[6], b[7]}), allow); err != nil {
			return err
		}
		return checkIP(host, netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}), allow)
	}
	if slices.Contains(metadataAddrs, ip) {
		return fmt.Errorf("%w: %s 是雲端 metadata 位址", ErrBlockedAddress, ip)
	}
	if allow.containsIP(ip) || allow.containsHost(host) {
		return nil
	}
	blocked := ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
	if !blocked {
		for _, p := range blockedPrefixes {
			if p.Contains(ip) {
				blocked = true
				break
			}
		}
	}
	if blocked {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
	}
	return nil
}

// ErrNoDialer 表示 Deps 缺少 Resolver 或 Dialer：不會退回系統的 resolver 與 dialer，
// 以免測試或設定遺漏時悄悄繞過注入點（NFR-TEST-1）。production 要明確傳入 SystemDeps()。
var ErrNoDialer = errors.New("netguard: Deps 缺少 Resolver 或 Dialer，拒絕連線（production 請使用 SystemDeps）")

// systemDialer 使用系統網路直接連線，只供 SystemDeps 使用。
type systemDialer struct{}

func (systemDialer) Dial(ctx context.Context, t Target) (net.Conn, error) {
	d := net.Dialer{Timeout: dialTimeout}
	return d.DialContext(ctx, t.Network, t.Addr())
}

// SystemDeps 回傳 production 使用的依賴：系統的 resolver、dialer 與根憑證。
func SystemDeps() Deps {
	return Deps{Resolver: net.DefaultResolver, Dialer: systemDialer{}}
}

// Transport 回傳依 d 建立的 *http.Transport：
// DialContext 先用 Resolver 解析主機，再把 Target 交給 Dialer；TLS 使用 RootCAs。
// Resolver 或 Dialer 為 nil 時，每次 dial 都回傳 ErrNoDialer。
//
// IP 政策（ADR-0014）在 dial 階段對「實際要連線的 IP」檢查，見 checkIP：
// 主機名稱解析後的每個 IP、IP 字面值、以及轉址每一跳的目的地都經過同一個檢查，
// 通過的才交給 Dialer；全部被擋下時錯誤符合 ErrBlockedAddress。
// 每次連線嘗試有 10 秒逾時；TLS 握手 10 秒、等待回應標頭 30 秒（GRD-R5）。
func Transport(d Deps) *http.Transport {
	return transportWithCheck(d, checkIP)
}

func privateHTTPTransport(d Deps) *http.Transport {
	return transportWithCheck(d, checkPrivateHTTP)
}

func transportWithCheck(d Deps, checkFn func(host string, ip netip.Addr, allow Allowlist) error) *http.Transport {
	res, dialer := d.Resolver, d.Dialer
	allow := d.mergedAllowlist()
	return &http.Transport{
		// 不使用環境變數的 proxy，避免繞過檢查。
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if res == nil || dialer == nil {
				return nil, ErrNoDialer
			}
			return dialWithCheck(ctx, res, dialer, allow, checkFn, network, addr)
		},
		TLSClientConfig:       &tls.Config{RootCAs: d.RootCAs, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   tlsHandshakeTimeout,
		ResponseHeaderTimeout: responseHeaderTimeout,
	}
}

func dial(ctx context.Context, res Resolver, dialer Dialer, allow Allowlist, network, addr string) (net.Conn, error) {
	return dialWithCheck(ctx, res, dialer, allow, checkIP, network, addr)
}

func dialWithCheck(ctx context.Context, res Resolver, dialer Dialer, allow Allowlist, checkFn func(string, netip.Addr, Allowlist) error, network, addr string) (net.Conn, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("netguard: invalid port %q", portStr)
	}
	var ips []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{ip}
	} else {
		ips, err = res.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("netguard: no addresses for %q", host)
	}
	var blockedErrs, dialErrs []error
	for _, ip := range ips {
		ip = ip.Unmap()
		// 只連通過政策的 IP；被擋下的略過。
		if err := checkFn(host, ip, allow); err != nil {
			blockedErrs = append(blockedErrs, fmt.Errorf("%w（主機 %s）", err, host))
			continue
		}
		conn, err := dialWithTimeout(ctx, dialer, Target{Network: "tcp", Host: host, IP: ip, Port: uint16(port)})
		if err == nil {
			return conn, nil
		}
		dialErrs = append(dialErrs, err)
	}
	if len(dialErrs) == 0 {
		// 全部被擋下才算被封鎖（GRD-R2）。
		return nil, errors.Join(blockedErrs...)
	}
	// 有通過檢查的 IP 但連線失敗：這是連線錯誤，不是封鎖。
	return nil, errors.Join(dialErrs...)
}

// dialWithTimeout 對單一 Target 連線，逾時 dialTimeout。
func dialWithTimeout(ctx context.Context, dialer Dialer, t Target) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	return dialer.Dial(ctx, t)
}
