package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/langtag"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/output"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/validate"
	"github.com/cxyfer/notesteme/internal/zhconv"
)

// 這個檔案是 prompt 的試跑（PRM-R6、PRM-R7 的輸出部分）：對指定影音的一段字幕，用指定的 prompt 版本與
// provider／model 跑一個 LLM 步驟，回傳輸出、驗證結果與預估花費。
//
// 試跑不經過 task queue 與 stage run，也不寫入任何東西：不建立產出、不改變步驟狀態、不寫 llm_chunks、
// 不加術語候選、不產生事件。它仍然受限流（Limiter）、netguard（provider client）、API key 取得與驗證重試規則約束。

const (
	// MaxPlaygroundCues 是一次試跑的字幕句數上限：避免一次花太多錢（超過回 422）。
	MaxPlaygroundCues = 200
	// playgroundTimeout 是一次試跑（含所有 chunk 與驗證重試）的時間上限。
	playgroundTimeout = 3 * time.Minute
	// maxPlaygrounds 是同時進行的試跑數上限；超過時請稍後再試（429）。
	maxPlaygrounds = 2
)

// playgroundSlots 讓同時進行的試跑不超過 maxPlaygrounds（跨請求共用）。
var playgroundSlots = make(chan struct{}, maxPlaygrounds)

// PlaygroundRequest 是一次試跑的請求。
type PlaygroundRequest struct {
	// Prompt 是 prompt 引用（"<id>"、"<id>@default"、"<id>@<N>"）；它的類型決定要跑哪個步驟。
	Prompt string
	// Item 是影音 ID 或短代號（例如 yt:abc123xxxxx）。
	Item string
	// FromMS、ToMS 是字幕範圍（毫秒）：開始時間在 [FromMS, ToMS) 的句子。
	FromMS, ToMS int64
	Provider     string
	Model        string
	// TargetLang 是選填的目標語言（BCP-47，只用於 translate 與 proofread；未指定時由 prompt 或設定推斷）。
	TargetLang string
}

// PlaygroundCue 是試跑輸出的一句。
type PlaygroundCue struct {
	Index   int    `json:"index"`
	StartMS int64  `json:"start_ms"`
	EndMS   int64  `json:"end_ms"`
	Text    string `json:"text"`
	// Original 是輸入的同一句（correct、translate、proofread 才有；segment 省略）。
	Original string `json:"original,omitempty"`
	// Reflection 是模型在反思潤飾中記下的理由（僅在啟用 reflect 時出現）。
	Reflection string `json:"reflection,omitempty"`
}

// PlaygroundResult 是試跑的結果。
type PlaygroundResult struct {
	// Stage 是跑的步驟（由 prompt 的類型決定）。
	Stage string
	// Prompt 是實際解析到的版本。
	Prompt ResolvedPrompt
	// Input 是範圍內送出的句數。
	Inputs int
	Output []PlaygroundCue
	// Passed 為 false 代表至少一個 chunk 驗證重試用盡（Output 中那段是步驟的退回內容），Errors 列出原因。
	Passed bool
	Errors []string
	Usage  llm.Usage
	// EstimateUSD 是花費；內建計價表沒有這個 model 的價格時為 nil。
	EstimateUSD *float64
}

// stageOfPrompt 依 prompt 的類型找出要跑的步驟；只有 segment、correct、translate、proofread 可以試跑，其餘回 422。
func stageOfPrompt(kind string) (string, error) {
	switch kind {
	case StageSegment, StageCorrect, StageTranslate, StageProofread:
		return kind, nil
	}
	return "", invalidFields([]validate.FieldError{{Path: "prompt", Message: fmt.Sprintf("類型 %s 的提示詞不能試跑（只有 segment、correct、translate、proofread）。", kind)}})
}

// itemByIDOrRef 用影音 ID 或短代號（yt:…、bili:…/p…、pod:…、local:…）找影音；垃圾桶中回 *InTrashError。
func (p *Pipeline) itemByIDOrRef(ctx context.Context, idOrRef string) (store.Item, error) {
	r := p.st.Read()
	var (
		it  store.Item
		err error
	)
	if platform, ext, part, ok := source.SplitRef(idOrRef); ok {
		it, err = r.ItemByKey(ctx, platform, ext, part)
	} else {
		it, err = r.ItemByID(ctx, idOrRef)
	}
	if err != nil {
		return store.Item{}, err
	}
	if it.DeletedAt != nil {
		return store.Item{}, &InTrashError{ItemID: it.ID}
	}
	return it, nil
}

// playgroundEffective 是試跑用的設定：影音最近一次設定快照（詞彙表、llm 區段、步驟專屬欄位如 min_similarity），
// 沒有快照時用內建預設。provider、model 與 prompt 由請求決定，不看快照。
func (p *Pipeline) playgroundEffective(ctx context.Context, itemID string) (Effective, error) {
	r := p.st.Read()
	runs, err := r.StageRunsByItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	for i := len(runs) - 1; i >= 0; i-- {
		raw, err := r.Snapshot(ctx, runs[i].ConfigSnapshotID)
		if err != nil {
			continue
		}
		if eff, err := ParseEffective(raw); err == nil {
			return eff, nil
		}
	}
	return BuildEffective()
}

// Playground 執行一次試跑。錯誤：*InvalidError（422：請求不正確、沒有字幕、沒有初譯、無法決定目標語言、範圍沒有句子或超過上限）、
// *InTrashError、store.ErrNotFound、ErrPromptNotFound 等（404）、
// *errclass.Error（缺 API key 是 needs_action、限流是 wait、provider 失敗是 retryable 等，API 層對應狀態碼）。
func (p *Pipeline) Playground(ctx context.Context, req PlaygroundRequest) (PlaygroundResult, error) {
	var fields []validate.FieldError
	if req.Provider == "" {
		fields = append(fields, validate.FieldError{Path: "provider", Message: "provider 是必要的。"})
	}
	if req.Model == "" {
		fields = append(fields, validate.FieldError{Path: "model", Message: "model 是必要的。"})
	}
	if req.Prompt == "" {
		fields = append(fields, validate.FieldError{Path: "prompt", Message: "prompt 是必要的。"})
	}
	if req.Item == "" {
		fields = append(fields, validate.FieldError{Path: "item", Message: "item 是必要的。"})
	}
	if req.ToMS <= req.FromMS {
		fields = append(fields, validate.FieldError{Path: "to", Message: "to 必須在 from 之後。"})
	}
	targetLangInput := strings.TrimSpace(req.TargetLang)
	if targetLangInput != "" && (len(targetLangInput) > maxNoteTitleLang || !output.ValidLang(targetLangInput)) {
		fields = append(fields, validate.FieldError{Path: "target_lang", Message: "不是正確的語言標記（BCP-47，例如 en、zh-Hant-TW）。"})
	}
	if len(fields) > 0 {
		return PlaygroundResult{}, invalidFields(fields)
	}
	if p.llm == nil || p.prompts == nil {
		return PlaygroundResult{}, errors.New("pipeline：沒有設定 LLM provider 或 prompt 庫")
	}
	if !p.llm.HasLLMProvider(req.Provider) {
		return PlaygroundResult{}, invalidFields([]validate.FieldError{{Path: "provider", Message: fmt.Sprintf("找不到 LLM provider「%s」。", req.Provider)}})
	}
	rp, err := p.prompts.ResolvePrompt(ctx, req.Prompt)
	if err != nil {
		return PlaygroundResult{}, err
	}
	stage, err := stageOfPrompt(rp.Kind)
	if err != nil {
		return PlaygroundResult{}, err
	}
	it, err := p.itemByIDOrRef(ctx, req.Item)
	if err != nil {
		return PlaygroundResult{}, err
	}
	eff, err := p.playgroundEffective(ctx, it.ID)
	if err != nil {
		return PlaygroundResult{}, err
	}
	settings, err := eff.LLM()
	if err != nil {
		return PlaygroundResult{}, err
	}
	extras, err := stageExtras(eff, stage)
	if err != nil {
		return PlaygroundResult{}, err
	}

	// 輸入：translate 與 proofread 走 translateSource（含使用者匯入的 edited）；segment 與 correct 找上游產出。
	r := p.st.Read()
	var (
		art   store.Artifact
		found bool
	)
	if stage == StageTranslate || stage == StageProofread {
		art, found, err = translateSource(ctx, r, it.ID, "")
	} else {
		art, found, err = translateInputFor(ctx, r, it.ID, stage)
	}
	if err != nil {
		return PlaygroundResult{}, err
	}
	if !found {
		return PlaygroundResult{}, invalidf("這部影音還沒有可以試跑的字幕，請先完成前面的步驟。")
	}
	tr, err := p.readTranscriptArtifact(ctx, art)
	if err != nil {
		return PlaygroundResult{}, err
	}
	var picked []subtitle.Cue
	var pickedIndices []int
	for idx, c := range tr.Cues {
		if c.StartMS >= req.FromMS && c.StartMS < req.ToMS {
			picked = append(picked, c)
			pickedIndices = append(pickedIndices, idx)
		}
	}
	switch {
	case len(picked) == 0:
		return PlaygroundResult{}, invalidFields([]validate.FieldError{{Path: "from", Message: "這個範圍內沒有字幕。"}})
	case len(picked) > MaxPlaygroundCues:
		return PlaygroundResult{}, invalidFields([]validate.FieldError{{Path: "to", Message: fmt.Sprintf("範圍內有 %d 句，試跑最多 %d 句，請縮小範圍。", len(picked), MaxPlaygroundCues)}})
	}

	srcLang := tr.Lang
	if srcLang == "" {
		srcLang = it.OriginalLang
	}
	meta, chapterStarts := llmMetadata(it)
	terms, err := p.glossaryTerms(ctx, it, eff)
	if err != nil {
		return PlaygroundResult{}, err
	}

	client, prov, release, err := p.llm.ClientWithConfig(ctx, req.Provider)
	if err != nil {
		return PlaygroundResult{}, err
	}
	defer release()

	pgCtx := playgroundContext{
		req:           req,
		targetLangIn:  targetLangInput,
		prov:          prov,
		rp:            rp,
		stage:         stage,
		it:            it,
		eff:           eff,
		settings:      settings,
		extras:        extras,
		tr:            tr,
		picked:        picked,
		pickedIndices: pickedIndices,
		srcLang:       srcLang,
		meta:          meta,
		chapterStarts: chapterStarts,
		terms:         terms,
	}

	var runStage func(context.Context, llm.Client, *meter, *int, *PlaygroundResult) error
	switch stage {
	case StageCorrect:
		runStage, err = p.preparePlaygroundCorrect(pgCtx)
	case StageSegment:
		runStage, err = p.preparePlaygroundSegment(pgCtx)
	case StageTranslate:
		runStage, err = p.preparePlaygroundTranslate(ctx, r, pgCtx)
	case StageProofread:
		runStage, err = p.preparePlaygroundProofread(ctx, r, pgCtx)
	default:
		return PlaygroundResult{}, fmt.Errorf("未支援的試跑步驟：%s", stage)
	}
	if err != nil {
		return PlaygroundResult{}, err
	}

	// 同時進行的試跑有上限；等不到名額就請 client 稍後再試。
	select {
	case playgroundSlots <- struct{}{}:
		defer func() { <-playgroundSlots }()
	default:
		return PlaygroundResult{}, &errclass.Error{
			Class: errclass.ClassWait, Source: "playground", Detail: "同時進行的試跑太多", RetryAfter: 2 * time.Second,
			Message: "同時進行的試跑太多，請稍後再試。",
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, playgroundTimeout)
	defer cancel()

	res := PlaygroundResult{Stage: stage, Prompt: rp, Inputs: len(picked), Passed: true, Errors: []string{}}
	// COST-R1：試跑也是付費的呼叫，每個請求記帳並受預算限制（COST-R5～R8），記在這部影音名下；
	// 不屬於任何任務與步驟，所以沒有 stage_run_id、task_id，attempt 一律是 1（COST 待決問題 C17）。
	pm := p.newMeter(store.Task{}, store.StageRun{Stage: stage}, it, prov, req.Model)
	var estIn int
	if err := runStage(runCtx, client, pm, &estIn, &res); err != nil {
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
			return PlaygroundResult{}, &errclass.Error{
				Class: errclass.ClassRetryable, Source: "playground", Detail: "試跑逾時", Message: "試跑逾時，請縮小範圍後再試。",
			}
		}
		return PlaygroundResult{}, err
	}

	// 花費：以 provider 回報的 token 用量為準；沒有用量時用 L2 的估算（輸入）與輸入為上界（輸出）。
	in, outTok := res.Usage.InputTokens, res.Usage.OutputTokens
	if in == 0 && outTok == 0 {
		in, outTok = estIn, estIn
	}
	if usd, ok := cost.EstimateLLM(req.Provider, req.Model, in, outTok); ok {
		res.EstimateUSD = &usd
	}
	if res.Output == nil {
		res.Output = []PlaygroundCue{}
	}
	return res, nil
}

type playgroundContext struct {
	req           PlaygroundRequest
	targetLangIn  string
	prov          llm.ProviderConfig
	rp            ResolvedPrompt
	stage         string
	it            store.Item
	eff           Effective
	settings      LLMSettings
	extras        map[string]any
	tr            subtitle.Transcript
	picked        []subtitle.Cue
	pickedIndices []int
	srcLang       string
	meta          llm.Metadata
	chapterStarts []time.Duration
	terms         []string
}

type playgroundReflectCue struct {
	I          int    `json:"i"`
	Reflection string `json:"reflection"`
}

func decodePlaygroundReflections(raw json.RawMessage) map[int]string {
	if len(raw) == 0 {
		return nil
	}
	var o struct {
		Cues []playgroundReflectCue `json:"cues"`
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return nil
	}
	out := make(map[int]string, len(o.Cues))
	for _, c := range o.Cues {
		if c.Reflection != "" {
			out[c.I] = c.Reflection
		}
	}
	return out
}

func playgroundRenderFixed(spec *llm.Spec, body string, vars llm.TemplateVars, meta llm.Metadata) (llm.Fixed, error) {
	fixed, err := llm.BuildFixed(spec, body, vars, meta)
	if err != nil {
		return llm.Fixed{}, invalidFields([]validate.FieldError{{Path: "prompt", Message: fmt.Sprintf("prompt 無法渲染：%s", err.Error())}})
	}
	return fixed, nil
}

func (p *Pipeline) runPlaygroundChunk(ctx context.Context, client llm.Client, prov llm.ProviderConfig, pm *meter, spec *llm.Spec, model string, fixed llm.Fixed, in llm.ChunkInput, maxRetries int, alwaysCharge bool, estIn *int, totalUsage *llm.Usage) (llm.ChunkResult, error) {
	limitKey := prov.EffectiveLimitKey()
	out, err := llm.RunChunk(ctx, llm.RunOptions{
		Client: client, Spec: spec, Model: model, Fixed: fixed, Input: in, MaxRetries: maxRetries,
		AfterRequest: pm.afterFunc(),
		BeforeRequest: pm.then(func(_ context.Context, attempt int, r llm.Request) error {
			tokens := llm.RequestTokens(r)
			*estIn += tokens
			if attempt > 0 || alwaysCharge {
				// 驗證重試或逐句補送立刻送出（LLM-R5），額度可以透支。
				p.llm.Limiter.Charge(limitKey, prov.Limits, tokens)
				return nil
			}
			if wait := p.llm.Limiter.Reserve(limitKey, prov.Limits, tokens); wait > 0 {
				// 同步請求不替 client 等：回報要等多久（LLM-R7）。
				return &errclass.Error{
					Class: errclass.ClassWait, Source: "llm:" + prov.ID, Detail: "速率限制", RetryAfter: wait,
					Message: fmt.Sprintf("LLM provider %s 的速率限制，請稍後再試。", prov.ID),
				}
			}
			return nil
		}),
	})
	totalUsage.Add(out.Usage)
	return out, err
}

func appendPlaygroundFallbackError(res *PlaygroundResult, chunkIdx int, fb *llm.ValidationError) {
	res.Passed = false
	msg := fmt.Sprintf("第 %d 段驗證失敗：%s", chunkIdx, fb.Reason)
	if fb.Message != "" {
		msg = fmt.Sprintf("第 %d 段驗證失敗（%s）：%s", chunkIdx, fb.Reason, compactOneLine(fb.Message))
	}
	res.Errors = append(res.Errors, msg)
}

func (p *Pipeline) preparePlaygroundCorrect(pc playgroundContext) (func(context.Context, llm.Client, *meter, *int, *PlaygroundResult) error, error) {
	def := llmStages[StageCorrect]
	spec := def.spec(pc.extras)
	cues := make([]llm.Cue, len(pc.picked))
	planCues := make([]llm.PlanCue, len(pc.picked))
	for k, c := range pc.picked {
		cues[k] = llm.Cue{I: k + 1, Text: c.Text}
		planCues[k] = llm.PlanCue{Start: time.Duration(c.StartMS) * time.Millisecond, Text: c.Text}
	}
	chunks := llm.PlanChunks(planCues, pc.chapterStarts, pc.settings.Chunk)
	meta := pc.meta
	meta.Glossary = glossaryForCorrect(pc.terms, pc.srcLang, pc.picked)
	fixed, err := playgroundRenderFixed(spec, pc.rp.Body, llm.TemplateVars{SourceLang: pc.srcLang, Mixed: pc.it.LangMixed}, meta)
	if err != nil {
		return nil, err
	}
	rangeTr := pc.tr
	rangeTr.Cues = pc.picked

	return func(runCtx context.Context, client llm.Client, pm *meter, estIn *int, res *PlaygroundResult) error {
		outputs := make([][]llm.Cue, len(chunks))
		for k, c := range chunks {
			in := llm.ChunkInput{Chunk: c, Chunks: len(chunks), Cues: cues[c.From-1 : c.To], Context: []llm.Cue{}}
			if c.HasContext() {
				in.Context = cues[c.ContextFrom-1 : c.ContextTo]
			}
			out, err := p.runPlaygroundChunk(runCtx, client, pc.prov, pm, spec, pc.req.Model, fixed, in, pc.settings.MaxValidationRetries, false, estIn, &res.Usage)
			if err != nil {
				return err
			}
			if out.Output == nil {
				appendPlaygroundFallbackError(res, c.Index, out.Fallback)
				outputs[k] = def.fallback(in)
				continue
			}
			if outputs[k], err = llm.DecodeCues(out.Output); err != nil {
				return fmt.Errorf("解析模型輸出：%w", err)
			}
		}
		merged, err := llm.MergeCues(chunks, outputs)
		if err != nil {
			return fmt.Errorf("合併 chunk 的輸出：%w", err)
		}
		applied, err := def.apply(rangeTr, merged)
		if err != nil {
			res.Passed = false
			res.Errors = append(res.Errors, "套用輸出失敗："+err.Error())
			return nil
		}
		oneToOne := len(applied.Cues) == len(pc.picked)
		for k, c := range applied.Cues {
			cue := PlaygroundCue{Index: k + 1, StartMS: c.StartMS, EndMS: c.EndMS, Text: c.Text}
			if oneToOne {
				cue.Original = pc.picked[k].Text
			}
			res.Output = append(res.Output, cue)
		}
		return nil
	}, nil
}

func (p *Pipeline) preparePlaygroundSegment(pc playgroundContext) (func(context.Context, llm.Client, *meter, *int, *PlaygroundResult) error, error) {
	spec := llm.SegmentSpec()
	ts, err := pc.eff.Timing()
	if err != nil {
		return nil, err
	}
	texts := make([]string, len(pc.picked))
	cues := make([]llm.Cue, len(pc.picked))
	planCues := make([]llm.PlanCue, len(pc.picked))
	for k, c := range pc.picked {
		texts[k] = c.Text
		cues[k] = llm.Cue{I: k + 1, Text: c.Text}
		planCues[k] = llm.PlanCue{Start: time.Duration(c.StartMS) * time.Millisecond, Text: c.Text}
	}
	rules, err := pc.eff.SubtitleRules(subtitle.ScriptOf(pc.srcLang, texts...))
	if err != nil {
		return nil, err
	}
	chunks := llm.PlanChunks(planCues, pc.chapterStarts, pc.settings.Chunk)
	meta := pc.meta
	meta.Glossary = glossaryForSource(pc.terms, pc.srcLang, pc.picked)
	fixed, err := playgroundRenderFixed(spec, pc.rp.Body, llm.TemplateVars{SourceLang: pc.srcLang, Mixed: pc.it.LangMixed}, meta)
	if err != nil {
		return nil, err
	}

	return func(runCtx context.Context, client llm.Client, pm *meter, estIn *int, res *PlaygroundResult) error {
		rawOutputs := make([]json.RawMessage, len(chunks))
		for k, c := range chunks {
			in := llm.ChunkInput{Chunk: c, Chunks: len(chunks), Cues: cues[c.From-1 : c.To], Context: []llm.Cue{}}
			if c.HasContext() {
				in.Context = cues[c.ContextFrom-1 : c.ContextTo]
			}
			out, err := p.runPlaygroundChunk(runCtx, client, pc.prov, pm, spec, pc.req.Model, fixed, in, pc.settings.MaxValidationRetries, false, estIn, &res.Usage)
			if err != nil {
				return err
			}
			if out.Output == nil {
				appendPlaygroundFallbackError(res, c.Index, out.Fallback)
				continue
			}
			rawOutputs[k] = out.Output
		}
		marks, err := mergeSegmentMarksFrom(cues, chunks, rawOutputs)
		if err != nil {
			res.Passed = false
			res.Errors = append(res.Errors, "套用輸出失敗："+err.Error())
			return nil
		}
		// 試跑不呼叫外部 ffmpeg / 不下載音訊（silences: nil），一律用 word 級時間或字數比例插值。
		b := &segBuilder{ctx: runCtx, cues: pc.picked, split: ts.SplitTiming, rules: rules, silences: nil}
		segCues, err := b.build(marks)
		if err != nil {
			res.Passed = false
			res.Errors = append(res.Errors, "套用輸出失敗："+err.Error())
			return nil
		}
		if !sameSegmentKeys(pc.picked, segCues) {
			res.Passed = false
			res.Errors = append(res.Errors, "套用輸出失敗：斷句後的文字與輸入不同")
			return nil
		}
		for _, c := range segCues {
			res.Output = append(res.Output, PlaygroundCue{Index: c.Index, StartMS: c.StartMS, EndMS: c.EndMS, Text: c.Text})
		}
		return nil
	}, nil
}

// resolvePlaygroundTargetLang 依序從請求的 target_lang、localize-* 提示詞名稱、設定快照的第一個非原文目標決定目標語言。
func resolvePlaygroundTargetLang(targetLangIn, promptID, srcLang string, eff Effective) (string, error) {
	if targetLangIn != "" {
		return langtag.Parse(targetLangIn).String(), nil
	}
	if suffix, ok := strings.CutPrefix(promptID, "localize-"); ok && output.ValidLang(suffix) {
		return langtag.Parse(suffix).String(), nil
	}
	lang, err := eff.Language()
	if err != nil {
		return "", err
	}
	for _, tp := range PlanTargets(srcLang, lang) {
		if tp.Kind != TargetSame {
			return tp.Lang, nil
		}
	}
	return "", invalidFields([]validate.FieldError{{Path: "target_lang", Message: "無法決定目標語言，請指定 target_lang。"}})
}

func (p *Pipeline) preparePlaygroundTranslate(ctx context.Context, r *store.Repo, pc playgroundContext) (func(context.Context, llm.Client, *meter, *int, *PlaygroundResult) error, error) {
	srcLang := pc.srcLang
	if langtag.IsChinese(srcLang) && langtag.ChineseScript(srcLang) == "" {
		srcLang = withDetectedScript(srcLang, pc.tr.Cues)
	}
	targetLang, err := resolvePlaygroundTargetLang(pc.targetLangIn, pc.rp.ID, srcLang, pc.eff)
	if err != nil {
		return nil, err
	}
	mode := llm.ModeTranslate
	if strings.HasPrefix(pc.rp.ID, "localize-") {
		mode = llm.ModeLocalize
	}
	reflect := mode == llm.ModeTranslate && extraBool(pc.extras, "reflect", false)
	ratio := lengthRatio(pc.extras)
	rules, formattedGlossary := glossaryForTarget(pc.terms, srcLang, targetLang, pc.picked)
	opts := llm.TranslateOptions{
		Target: targetLang, Mode: mode, Reflect: reflect, MinRatio: ratio[0], MaxRatio: ratio[1],
		MinSimilarity: llm.DefaultLocalizeSimilarity, Glossary: formattedGlossary, GlossaryRules: rules,
	}
	spec := llm.TranslateSpec(opts)

	srcTexts := make([]string, len(pc.picked))
	var table zhconv.Table
	hasTable := false
	if mode == llm.ModeLocalize {
		table, hasTable = zhconv.TableFor(srcLang, targetLang, zhconv.StrategyLocalize)
	}
	for k, c := range pc.picked {
		src := subtitle.JoinCueLines(c.Text)
		srcTexts[k] = src
		if hasTable {
			if srcTexts[k], err = convertText(table, src); err != nil {
				return nil, fmt.Errorf("轉換 cue %d（%s）：%w", k+1, table, err)
			}
		}
	}

	var units []llm.Unit
	if mode == llm.ModeLocalize {
		units = make([]llm.Unit, len(srcTexts))
		for k := range units {
			units[k] = llm.Unit{First: k, Count: 1}
		}
	} else {
		units = llm.BuildUnits(srcTexts)
	}
	planCues := make([]llm.PlanCue, len(units))
	cues := make([]llm.Cue, len(units))
	ctxCues := make([]llm.Cue, len(units))
	for k, u := range units {
		parts := srcTexts[u.First : u.First+u.Count]
		cues[k] = llm.Cue{I: u.First + 1, Text: strings.Join(parts, llm.SplitMarker)}
		ctxCues[k] = llm.Cue{I: u.First + 1, Text: strings.Join(parts, " ")}
		planCues[k] = llm.PlanCue{Start: time.Duration(pc.picked[u.First].StartMS) * time.Millisecond, Text: cues[k].Text}
	}
	chunks := llm.PlanChunks(planCues, pc.chapterStarts, pc.settings.Chunk)

	meta := pc.meta
	meta.Glossary = formattedGlossary
	if sumCtx, serr := p.loadUpstreamSummary(ctx, r, pc.it.ID); serr != nil {
		return nil, serr
	} else {
		meta.Summary = sumCtx
	}
	fixed, err := playgroundRenderFixed(spec, pc.rp.Body, llm.TemplateVars{SourceLang: srcLang, TargetLang: targetLang, Mixed: pc.it.LangMixed}, meta)
	if err != nil {
		return nil, err
	}

	return func(runCtx context.Context, client llm.Client, pm *meter, estIn *int, res *PlaygroundResult) error {
		finalText := make([]string, len(pc.picked))
		finalRefl := make([]string, len(pc.picked))
		seen := make([]bool, len(pc.picked))

		attachReflections := func(chunkUnits []llm.Unit, sent []llm.Cue, chunkRes llm.ChunkResult, results map[int]trnCueOut, chunkRefl map[int]string) {
			if !reflect {
				return
			}
			raw := chunkRes.Output
			if raw == nil && chunkRes.Fallback != nil {
				raw = chunkRes.Fallback.Output
			}
			reflMap := decodePlaygroundReflections(raw)
			for k, u := range chunkUnits {
				refl := reflMap[sent[k].I]
				if refl == "" {
					continue
				}
				for idx := u.First; idx < u.First+u.Count; idx++ {
					if out, ok := results[idx]; ok && out.Reason == "" {
						chunkRefl[idx] = refl
					}
				}
			}
		}

		for _, c := range chunks {
			chunkUnits := units[c.From-1 : c.To]
			in := llm.ChunkInput{Chunk: c, Chunks: len(chunks), Cues: cues[c.From-1 : c.To], Context: []llm.Cue{}}
			if c.HasContext() {
				in.Context = ctxCues[c.ContextFrom-1 : c.ContextTo]
			}
			out, err := p.runPlaygroundChunk(runCtx, client, pc.prov, pm, spec, pc.req.Model, fixed, in, pc.settings.MaxValidationRetries, false, estIn, &res.Usage)
			if err != nil {
				return err
			}
			if out.Output == nil {
				appendPlaygroundFallbackError(res, c.Index, out.Fallback)
			}
			results := map[int]trnCueOut{}
			chunkRefl := map[int]string{}
			var redo []llm.Unit
			collectTranslateUnits(opts, srcTexts, chunkUnits, in.Cues, out, results, &redo)
			attachReflections(chunkUnits, in.Cues, out, results, chunkRefl)

			if len(redo) > 0 {
				var redoCues []llm.Cue
				var singles []llm.Unit
				for _, u := range redo {
					for k := u.First; k < u.First+u.Count; k++ {
						redoCues = append(redoCues, llm.Cue{I: k + 1, Text: srcTexts[k]})
						singles = append(singles, llm.Unit{First: k, Count: 1})
					}
				}
				in2 := llm.ChunkInput{Chunk: c, Chunks: len(chunks), Context: in.Context, Cues: redoCues}
				out2, err := p.runPlaygroundChunk(runCtx, client, pc.prov, pm, spec, pc.req.Model, fixed, in2, pc.settings.MaxValidationRetries, true, estIn, &res.Usage)
				if err != nil {
					return err
				}
				if out2.Output == nil {
					appendPlaygroundFallbackError(res, c.Index, out2.Fallback)
				}
				var again []llm.Unit
				collectTranslateUnits(opts, srcTexts, singles, redoCues, out2, results, &again)
				attachReflections(singles, redoCues, out2, results, chunkRefl)
			}

			for _, u := range chunkUnits {
				for idx := u.First; idx < u.First+u.Count; idx++ {
					if seen[idx] {
						continue
					}
					seen[idx] = true
					if r, ok := results[idx]; ok {
						finalText[idx] = r.Text
					} else {
						finalText[idx] = srcTexts[idx]
					}
					finalRefl[idx] = chunkRefl[idx]
				}
			}
		}

		for k, c := range pc.picked {
			res.Output = append(res.Output, PlaygroundCue{
				Index:      k + 1,
				StartMS:    c.StartMS,
				EndMS:      c.EndMS,
				Text:       finalText[k],
				Original:   c.Text,
				Reflection: finalRefl[k],
			})
		}
		return nil
	}, nil
}

func (p *Pipeline) preparePlaygroundProofread(ctx context.Context, r *store.Repo, pc playgroundContext) (func(context.Context, llm.Client, *meter, *int, *PlaygroundResult) error, error) {
	srcLang := pc.srcLang
	if langtag.IsChinese(srcLang) && langtag.ChineseScript(srcLang) == "" {
		srcLang = withDetectedScript(srcLang, pc.tr.Cues)
	}
	targetLang, err := resolvePlaygroundTargetLang(pc.targetLangIn, pc.rp.ID, srcLang, pc.eff)
	if err != nil {
		return nil, err
	}
	arts, err := r.CurrentArtifacts(ctx, pc.it.ID, "transcript")
	if err != nil {
		return nil, err
	}
	var draftArt *store.Artifact
	for i := len(arts) - 1; i >= 0; i-- {
		a := arts[i]
		if a.Kind == "transcript" && a.Variant == string(subtitle.VariantTranslated) && sameLang(a.Lang, targetLang) {
			draftArt = &a
			break
		}
	}
	if draftArt == nil {
		return nil, invalidFields([]validate.FieldError{{Path: "target_lang", Message: fmt.Sprintf("這部影音還沒有 %s 的初譯字幕，請先完成翻譯。", targetLang)}})
	}
	draftTr, err := p.readTranscriptArtifact(ctx, *draftArt)
	if err != nil {
		return nil, err
	}
	if len(draftTr.Cues) != len(pc.tr.Cues) {
		return nil, invalidf("%s 的初譯句數（%d）與原文（%d）不符，無法雙語校對", targetLang, len(draftTr.Cues), len(pc.tr.Cues))
	}
	draftPicked := make([]subtitle.Cue, len(pc.pickedIndices))
	for k, idx := range pc.pickedIndices {
		draftPicked[k] = draftTr.Cues[idx]
	}

	reflect := extraBool(pc.extras, "reflect", true)
	minSimilarity := extraFloat(pc.extras, "min_similarity", llm.DefaultProofreadSimilarity)
	ratio := lengthRatio(pc.extras)
	rules, formattedGlossary := glossaryForTarget(pc.terms, srcLang, targetLang, pc.picked)
	opts := llm.ProofreadOptions{
		Source: srcLang, Target: targetLang, Reflect: reflect, MinRatio: ratio[0], MaxRatio: ratio[1],
		MinSimilarity: minSimilarity, Glossary: formattedGlossary, GlossaryRules: rules,
	}
	spec := llm.ProofreadSpec(opts)

	cues := make([]llm.ProofreadCue, len(pc.picked))
	ctxCues := make([]llm.ProofreadContextCue, len(pc.picked))
	planCues := make([]llm.PlanCue, len(pc.picked))
	for k, sc := range pc.picked {
		dc := draftPicked[k]
		srcText := subtitle.JoinCueLines(sc.Text)
		draftText := subtitle.JoinCueLines(dc.Text)
		cues[k] = llm.ProofreadCue{I: k + 1, Source: srcText, Draft: draftText}
		ctxCues[k] = llm.ProofreadContextCue{I: k + 1, Source: srcText, Text: draftText}
		planCues[k] = llm.PlanCue{Start: time.Duration(sc.StartMS) * time.Millisecond, Text: srcText + " " + draftText}
	}
	chunks := llm.PlanChunks(planCues, pc.chapterStarts, pc.settings.Chunk)

	meta := pc.meta
	meta.Glossary = formattedGlossary
	if sumCtx, serr := p.loadUpstreamSummary(ctx, r, pc.it.ID); serr != nil {
		return nil, serr
	} else {
		meta.Summary = sumCtx
	}
	fixed, err := playgroundRenderFixed(spec, pc.rp.Body, llm.TemplateVars{SourceLang: srcLang, TargetLang: targetLang, Mixed: pc.it.LangMixed}, meta)
	if err != nil {
		return nil, err
	}

	return func(runCtx context.Context, client llm.Client, pm *meter, estIn *int, res *PlaygroundResult) error {
		finalText := make([]string, len(draftPicked))
		finalRefl := make([]string, len(draftPicked))
		seen := make([]bool, len(draftPicked))

		for _, c := range chunks {
			in := llm.ChunkInput{
				Chunk: c, Chunks: len(chunks), ProofreadCues: cues[c.From-1 : c.To],
				ProofreadContext: []llm.ProofreadContextCue{},
			}
			if c.HasContext() {
				in.ProofreadContext = ctxCues[c.ContextFrom-1 : c.ContextTo]
			}
			out, err := p.runPlaygroundChunk(runCtx, client, pc.prov, pm, spec, pc.req.Model, fixed, in, pc.settings.MaxValidationRetries, false, estIn, &res.Usage)
			if err != nil {
				return err
			}
			if out.Output == nil {
				appendPlaygroundFallbackError(res, c.Index, out.Fallback)
			}
			collected := collectProofreadChunk(opts, in.ProofreadCues, out)
			var reflMap map[int]string
			if reflect {
				raw := out.Output
				if raw == nil && out.Fallback != nil {
					raw = out.Fallback.Output
				}
				reflMap = decodePlaygroundReflections(raw)
			}
			for _, cue := range collected.Cues {
				idx := cue.I - 1
				if idx < 0 || idx >= len(finalText) || seen[idx] {
					continue
				}
				seen[idx] = true
				finalText[idx] = cue.Text
				if cue.Reason == "" && reflMap != nil {
					finalRefl[idx] = reflMap[cue.I]
				}
			}
		}

		for k, dc := range draftPicked {
			text := finalText[k]
			if !seen[k] {
				text = dc.Text
			}
			res.Output = append(res.Output, PlaygroundCue{
				Index:      k + 1,
				StartMS:    dc.StartMS,
				EndMS:      dc.EndMS,
				Text:       text,
				Original:   dc.Text,
				Reflection: finalRefl[k],
			})
		}
		return nil
	}, nil
}

// compactOneLine 把訊息壓成單行，給錯誤清單用。
func compactOneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
