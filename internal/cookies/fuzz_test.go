package cookies

import (
	"strings"
	"testing"
)

// 使用者貼上的 cookie 內容不可信，正規化不得 panic；成功時必為 Netscape 格式且再次正規化冪等。
func FuzzNormalize(f *testing.F) {
	f.Add("youtube", "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tSID\tabc\n")
	f.Add("bilibili", "SESSDATA=abc; bili_jct=x")
	f.Add("bilibili", `[{"name":"SESSDATA","value":"v","domain":".bilibili.com"}]`)
	f.Add("youtube", "\x00\xff\t\t\t\t\t\t")
	f.Fuzz(func(t *testing.T, platform, content string) {
		out, n, err := Normalize(platform, content)
		if err != nil {
			return
		}
		if n <= 0 || !strings.HasPrefix(out, "# Netscape HTTP Cookie File\n") {
			t.Fatalf("Normalize(%q) 回傳異常結果 n=%d out=%q", platform, n, out)
		}
		out2, n2, err2 := Normalize(platform, out)
		if err2 != nil || n2 != n || out2 != out {
			t.Fatalf("Normalize(%q) 非冪等：(%d, %v) vs (%d, %v)", platform, n, err, n2, err2)
		}
	})
}
