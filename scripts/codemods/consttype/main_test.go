package main

import (
	"strings"
	"testing"
)

func TestRewriteAddsTypeOnlyToMatchingUntypedConsts(t *testing.T) {
	in := `package demo

// SourceComment 不應被誤改
const (
	SourceA = "a"
	SourceB = "b"
	OtherC  = "SourceA"
)
`
	out, n, err := rewrite("demo.go", []byte(in), "Source", "SourceKind")
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("changed = %d，預期 2", n)
	}
	got := string(out)
	if !strings.Contains(got, `SourceA SourceKind = "a"`) || !strings.Contains(got, `SourceB SourceKind = "b"`) {
		t.Fatalf("未套用型別：\n%s", got)
	}
	if strings.Contains(got, "OtherC SourceKind") || !strings.Contains(got, `"SourceA"`) {
		t.Fatalf("誤改了非目標常數或字串：\n%s", got)
	}
}
