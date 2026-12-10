package notes

import (
	"strings"
	"testing"
	"unicode"

	"pgregory.net/rapid"
)

func genUntrustedMarkdown(t *rapid.T) string {
	fragments := rapid.SliceOfN(rapid.OneOf(
		rapid.String(),
		rapid.SampledFrom([]string{
			"<script>alert(1)</script>",
			"<% tp.file.title %>",
			"# 標題",
			"## 副標題",
			"===",
			"---",
			"[x](javascript:alert(1))",
			"[ok](https://example.test/a)",
			"![img](https://evil.test/x.png)",
			"[[secret-note]]",
			"![[embed.png]]",
			"[[cue:3]]",
			"[[cue:999]]",
			"```dataviewjs\nalert(1)\n```",
			"~~~templater\n<% x %>\n~~~",
			"```go\nfmt.Println(1)",
			"`= this.file.name`",
			"`$= dv.current()`",
			"[ref]: javascript:alert(1)",
			"a\x00b\x07c\u202ed",
		}),
	), 0, 12).Draw(t, "fragments")
	return strings.Join(fragments, "\n")
}

// TestPropSanitizeInvariantsAndIdempotent 驗證筆記消毒對任意不可信輸入皆遵守 NOTE-R8 安全不變量且具冪等性。
func TestPropSanitizeInvariantsAndIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		raw := genUntrustedMarkdown(t)
		keep := func(n int) bool { return n == 3 }

		body := SanitizeBody(raw, keep)
		if strings.ContainsAny(body, "<>") {
			t.Fatalf("SanitizeBody 輸出不可含未跳脫的 < 或 >：%q", body)
		}
		for _, r := range body {
			if r != '\n' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) && r != '\u200d' {
				t.Fatalf("SanitizeBody 輸出含未清除的控制字元 %U：%q", r, body)
			}
		}
		// 所有程式碼區塊必須成對閉合，且不可保留危險語言標記。
		var openFence string
		for _, line := range strings.Split(body, "\n") {
			if openFence != "" {
				if fenceClose(line, openFence) {
					openFence = ""
				}
				continue
			}
			if m := fenceOpen(line); m != nil {
				openFence = m[2]
				lang, _, _ := strings.Cut(strings.TrimSpace(m[3]), " ")
				if dangerousFenceLangs[strings.ToLower(strings.Trim(lang, "{}."))] {
					t.Fatalf("SanitizeBody 殘留危險程式碼區塊語言 %q：%q", lang, line)
				}
			}
		}
		if openFence != "" {
			t.Fatalf("SanitizeBody 輸出有未閉合的程式碼區塊 %q：%q", openFence, body)
		}

		// SanitizeInline 不可含換行、<、>、控制字元，且再消毒一次必須完全一致（冪等性）。
		inline1 := SanitizeInline(raw)
		if strings.ContainsAny(inline1, "\n\r<>") {
			t.Fatalf("SanitizeInline 含禁止字元：%q", inline1)
		}
		inline2 := SanitizeInline(inline1)
		if inline2 != inline1 {
			t.Fatalf("SanitizeInline 不具冪等性：\nfirst:  %q\nsecond: %q", inline1, inline2)
		}
	})
}
