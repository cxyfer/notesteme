package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRepairJSONObjectWithValidate(t *testing.T) {
	spec := CorrectSpecWith(0)
	in := correctInput(1)

	passCases := []struct {
		name string
		raw  string
		want string
	}{
		{
			"think 標籤與 code fence",
			"<think>analyze first\ncheck</think>\n```json\n{\"cues\":[{\"i\":1,\"text\":\"a\"}]}\n```",
			`{"cues":[{"i":1,"text":"a"}]}`,
		},
		{
			"前導說明文字與尾隨逗號",
			"Here is the corrected output:\n{\"cues\":[{\"i\":1,\"text\":\"a,}\",},],}\nDone!",
			`{"cues":[{"i":1,"text":"a,}"}]}`,
		},
		{
			"純尾隨逗號",
			`{"cues":[{"i":1,"text":"a"},],}`,
			`{"cues":[{"i":1,"text":"a"}]}`,
		},
	}
	for _, tc := range passCases {
		got, verr := spec.Validate(in, []byte(tc.raw))
		if verr != nil {
			t.Errorf("%s：不該失敗：%v", tc.name, verr)
			continue
		}
		if string(got) != tc.want {
			t.Errorf("%s：got = %s，want = %s", tc.name, got, tc.want)
		}
	}

	// 修復後仍必須通過嚴格 schema 檢查（拒絕額外欄位）。
	if _, verr := spec.Validate(in, []byte("```json\n{\"cues\":[{\"i\":1,\"text\":\"a\"}],\"evil\":true}\n```")); verr == nil || verr.Reason != ReasonSchema {
		t.Errorf("修復後應仍拒絕 schema 外欄位：%v", verr)
	}

	// 多餘的第二個 JSON 物件不可被吞掉。
	if _, verr := spec.Validate(in, []byte(`{"cues":[]} {"x":1}`)); verr == nil || verr.Reason != ReasonInvalidJSON {
		t.Errorf("兩個並列 JSON 應保持 invalid_json：%v", verr)
	}
}

func FuzzRepairJSON(f *testing.F) {
	for _, s := range []string{
		`{"cues":[{"i":1,"text":"a"},]}`,
		"<think>x</think>```json\n{\"a\":1,}\n```",
		`prefix {"a":"} \""} suffix`,
		`{"a":1} {"b":2}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		repaired, ok := repairJSONObject(b)
		if !ok {
			return
		}
		trimmed := strings.TrimSpace(string(repaired))
		if !strings.HasPrefix(trimmed, "{") {
			t.Fatalf("修復結果不是以 { 開頭：%q", trimmed)
		}
		var v any
		_ = json.Unmarshal(repaired, &v)
	})
}
