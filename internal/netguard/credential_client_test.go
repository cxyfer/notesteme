package netguard

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
)

// 驗證 NewCredentialClient（RequirePrivateForHTTP: true）：
// 1) 放行命中 allow_private 的私網 http://
// 2) 擋下公網 http://（防明文傳送憑證）
// 3) 擋下未在 allow_private 中的私網 http://
// 4) 即使 allow_private 包含 169.254.0.0/16 仍永遠封鎖雲端 metadata
// 5) 禁止 HTTP 轉址（http.ErrUseLastResponse）
func TestNewCredentialClientPrivateHTTPPolicy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/target", http.StatusFound)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	allow, err := ParseAllowlist([]string{"127.0.0.1/32", "192.168.1.0/24", "169.254.0.0/16"})
	if err != nil {
		t.Fatal(err)
	}

	makeClient := func(ips ...string) (*http.Client, *recDialer) {
		parsed := make([]netip.Addr, len(ips))
		for i, s := range ips {
			parsed[i] = netip.MustParseAddr(s)
		}
		d := &recDialer{addr: srv.Listener.Addr().String()}
		c := NewCredentialClient(Deps{
			AllowPrivate: allow,
			Resolver:     stubResolver{ips: parsed},
			Dialer:       d,
		})
		return c, d
	}

	// 1) 放行 allow_private 中的私網 http://
	c, d := makeClient("192.168.1.10")
	resp, err := c.Get("http://internal.local:8080/v1/models")
	if err != nil {
		t.Fatalf("allow_private 私網 http 應放行：%v", err)
	}
	resp.Body.Close()
	if len(d.targets) != 1 {
		t.Fatalf("預期撥接 1 次，得到 %d", len(d.targets))
	}

	// 2) 禁止轉址
	resp, err = c.Get("http://internal.local:8080/redirect")
	if err != nil {
		t.Fatalf("302 應直接回傳而非失敗：%v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("status = %d，預期 302（不跟隨轉址）", resp.StatusCode)
	}

	// 3) 擋下公網 http://（即使 DNS 解析為公網 IP）
	cPub, dPub := makeClient("93.184.216.34")
	if _, err := cPub.Get("http://public.example.com/v1/models"); err == nil {
		t.Fatal("公網 http:// 應被封鎖")
	} else if !errors.Is(err, ErrBlockedAddress) {
		t.Errorf("公網 http:// 應回傳 ErrBlockedAddress，得到 %T: %v", err, err)
	}
	if len(dPub.targets) != 0 {
		t.Errorf("被封鎖時不應撥接：%v", dPub.targets)
	}

	// 4) 擋下未列於 allow_private 的私網 http://
	cPriv, dPriv := makeClient("10.0.0.5")
	if _, err := cPriv.Get("http://unlisted.local/v1/models"); err == nil {
		t.Fatal("未列於 allow_private 的私網 http:// 應被封鎖")
	}
	if len(dPriv.targets) != 0 {
		t.Errorf("未允許私網不應撥接：%v", dPriv.targets)
	}

	// 5) 永遠封鎖雲端 metadata IP
	cMeta, dMeta := makeClient("169.254.169.254")
	if _, err := cMeta.Get("http://metadata.local/latest"); err == nil {
		t.Fatal("雲端 metadata IP 必須永遠封鎖")
	}
	if len(dMeta.targets) != 0 {
		t.Errorf("metadata IP 不應撥接：%v", dMeta.targets)
	}
}
