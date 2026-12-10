package notes

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

var updateGolden = flag.Bool("update", false, "更新 testdata/*.golden 快照檔案")

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("讀取 golden 檔 %s 失敗（可用 go test -update 產生）：%v", path, err)
	}
	want := string(wantBytes)
	if got != want {
		t.Fatalf("輸出與 %s 不符：\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

func TestGoldenRenderNotes(t *testing.T) {
	t.Run("builtin_note", func(t *testing.T) {
		md, checks := render(t, sampleInput(), BuiltinTemplateBody)
		if !Passed(checks) {
			t.Fatalf("內建範例筆記未通過自動檢查：%+v", checks)
		}
		assertGolden(t, "builtin_note.md.golden", md)
	})

	t.Run("hostile_note_sanitized", func(t *testing.T) {
		in := sampleInput()
		in.Front.Title = "Kernel: \"part 1\" #2 --- evil: yes\nnotesteme_status: \"hacked\""
		in.Title = in.Front.Title
		in.Sections[0].Body = "Click [bad](javascript:alert(1)) and <script>alert(2)</script>\n\n```dataview\nLIST\n```"
		md, checks := render(t, in, BuiltinTemplateBody)
		if !Passed(checks) {
			t.Fatalf("中和後的筆記未通過自動檢查：%+v", checks)
		}
		assertGolden(t, "hostile_note.md.golden", md)
	})
}
