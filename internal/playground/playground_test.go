package playground

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

func TestValidateRequestAndStageOfPrompt(t *testing.T) {
	_, fields := ValidateRequest(Request{FromMS: 100, ToMS: 100, TargetLang: "bad lang!"})
	if len(fields) != 6 {
		t.Fatalf("預期 6 個欄位錯誤，實際 %d：%+v", len(fields), fields)
	}
	tl, fields := ValidateRequest(Request{
		Provider: "anthropic", Model: "claude-sonnet-4-6", Prompt: "correct-default",
		Item: "yt:abc", FromMS: 0, ToMS: 1000, TargetLang: " zh-Hant-TW ",
	})
	if len(fields) != 0 || tl != "zh-Hant-TW" {
		t.Fatalf("合法請求失敗：tl=%q fields=%+v", tl, fields)
	}

	for _, ok := range []string{profile.StageSegment, profile.StageCorrect, profile.StageTranslate, profile.StageProofread} {
		if st, fe := StageOfPrompt(ok); fe != nil || st != ok {
			t.Errorf("StageOfPrompt(%q) = (%q, %+v)", ok, st, fe)
		}
	}
	if _, fe := StageOfPrompt(profile.StageNote); fe == nil || fe.Path != "prompt" {
		t.Errorf("note 提示詞不應允許試跑：%+v", fe)
	}
}

func TestPickCues(t *testing.T) {
	cues := []subtitle.Cue{
		{Index: 1, StartMS: 0, EndMS: 1000, Text: "a"},
		{Index: 2, StartMS: 1000, EndMS: 2000, Text: "b"},
		{Index: 3, StartMS: 2000, EndMS: 3000, Text: "c"},
	}
	picked, idx, fe := PickCues(cues, 1000, 3000)
	if fe != nil || len(picked) != 2 || idx[0] != 1 || idx[1] != 2 {
		t.Fatalf("PickCues 結果異常：picked=%d idx=%v fe=%+v", len(picked), idx, fe)
	}
	if _, _, fe := PickCues(cues, 5000, 6000); fe == nil || fe.Path != "from" {
		t.Errorf("空範圍應回 from 錯誤：%+v", fe)
	}
	many := make([]subtitle.Cue, MaxCues+1)
	for i := range many {
		many[i] = subtitle.Cue{Index: i + 1, StartMS: int64(i * 100), EndMS: int64((i + 1) * 100), Text: "x"}
	}
	if _, _, fe := PickCues(many, 0, int64((MaxCues+2)*100)); fe == nil || fe.Path != "to" {
		t.Errorf("超過 MaxCues 應回 to 錯誤：%+v", fe)
	}
}

func TestResolveTargetLang(t *testing.T) {
	eff := profile.Effective{"language": map[string]any{"targets": []any{"en", "ja"}}}
	if got, fe, err := ResolveTargetLang("zh_hant_tw", "translate-default", "en", eff); err != nil || fe != nil || got != "zh-Hant-TW" {
		t.Fatalf("明確指定 target_lang 失敗：%q %+v %v", got, fe, err)
	}
	if got, fe, err := ResolveTargetLang("", "localize-zh-Hant-TW", "zh-Hans", eff); err != nil || fe != nil || got != "zh-Hant-TW" {
		t.Fatalf("localize 前綴推斷失敗：%q %+v %v", got, fe, err)
	}
	if got, fe, err := ResolveTargetLang("", "translate-default", "en", eff); err != nil || fe != nil || got != "ja" {
		t.Fatalf("設定快照推斷失敗：%q %+v %v", got, fe, err)
	}
	sameEff := profile.Effective{"language": map[string]any{"targets": []any{"en"}}}
	if _, fe, err := ResolveTargetLang("", "translate-default", "en", sameEff); err != nil || fe == nil || fe.Path != "target_lang" {
		t.Fatalf("無法推斷時應回 target_lang 錯誤：fe=%+v err=%v", fe, err)
	}
}

func TestSlotsAndHelpers(t *testing.T) {
	s := NewSlots(2)
	r1, err := s.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if s.InUse() != 2 {
		t.Fatalf("InUse = %d，預期 2", s.InUse())
	}
	if _, err := s.Acquire(); err == nil {
		t.Fatal("額滿時應回傳錯誤")
	} else {
		var ce *errclass.Error
		if !errors.As(err, &ce) || ce.Class != errclass.ClassWait {
			t.Errorf("額滿錯誤類別應為 ClassWait：%v", err)
		}
	}
	r1()
	r2()
	if s.InUse() != 0 {
		t.Fatalf("歸還後 InUse = %d", s.InUse())
	}

	refl := DecodeReflections(json.RawMessage(`{"cues":[{"i":1,"reflection":"keep"},{"i":2,"reflection":""}]}`))
	if refl[1] != "keep" || len(refl) != 1 {
		t.Fatalf("DecodeReflections 異常：%v", refl)
	}
	if DecodeReflections(nil) != nil || DecodeReflections(json.RawMessage(`bad`)) != nil {
		t.Error("空或無效 JSON 應回 nil")
	}

	res := Result{Passed: true}
	AppendFallbackError(&res, 2, &llm.ValidationError{Reason: "count", Message: "line1\n  line2"})
	if res.Passed || len(res.Errors) != 1 || !strings.Contains(res.Errors[0], "line1 line2") {
		t.Fatalf("AppendFallbackError 異常：%+v", res)
	}
	ApplyCost(&res, "anthropic", "claude-sonnet-4-6", 1000)
	if res.Output == nil || res.EstimateUSD != nil {
		t.Fatalf("ApplyCost 異常：%+v", res)
	}

	if _, fe := RenderFixed(llm.CorrectSpec(), "{{unknown_var}}", llm.TemplateVars{}, llm.Metadata{}); fe == nil || fe.Path != "prompt" {
		t.Fatalf("未知變數應回傳 prompt 欄位錯誤：%+v", fe)
	}
	if fixed, fe := RenderFixed(llm.CorrectSpec(), "ok {{source_lang}}", llm.TemplateVars{SourceLang: "en"}, llm.Metadata{}); fe != nil || fixed.System == "" {
		t.Fatalf("合法模板渲染失敗：fe=%+v", fe)
	}
}
