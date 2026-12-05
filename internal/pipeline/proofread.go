package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

// prfTarget 是 proofread 要校對的一個目標語言（對應一份現行 VariantTranslated 產出）。
type prfTarget struct {
	Lang      string `json:"lang"`
	DraftID   string `json:"draft_id"`
	DraftSHA  string `json:"draft_sha"`
	DraftExec string `json:"draft_executor,omitempty"`
	Key       string `json:"key,omitempty"`
	Reuse     string `json:"reuse,omitempty"`
	Offset    int    `json:"offset,omitempty"`
	Chunks    int    `json:"chunks,omitempty"`
}

// prfChunkPlan 是 proofread 的 llm_chunks.plan_json；與 trnChunkPlan 相容以共用 chunkspans 解析。
type prfChunkPlan struct {
	llm.Chunk
	Chunks   int         `json:"chunks"`
	Input    string      `json:"input"`
	Target   int         `json:"target"`
	Targets  []prfTarget `json:"targets"`
	Glossary []string    `json:"glossary,omitzero"`
}

type prfBase struct {
	cfg           StageConfig
	settings      LLMSettings
	prompt        ResolvedPrompt
	sourceArt     store.Artifact
	sourceTr      subtitle.Transcript
	sourceLang    string
	draftArts     []store.Artifact
	meta          llm.Metadata
	chapters      []time.Duration
	glossary      []string
	reflect       bool
	includeNonLLM bool
	minSimilarity float64
	ratio         [2]float64
	extras        map[string]any
}

type prfJob struct {
	target    prfTarget
	draftTr   subtitle.Transcript
	opts      llm.ProofreadOptions
	spec      *llm.Spec
	cues      []llm.ProofreadCue
	context   []llm.ProofreadContextCue
	chunks    []llm.Chunk
	fixed     llm.Fixed
	fixedSHA  string
	paramsSHA string
}

// runProofreadLLM 是 proofread 走 api 或 agent executor 的任務，依 payload 的 phase 分派。
func (p *Pipeline) runProofreadLLM(ctx context.Context, t store.Task, run store.StageRun, it store.Item, eff Effective, pl llmPayload) (result, error) {
	switch {
	case t.ChunkIndex != nil:
		return p.prfChunk(ctx, t, run, it, eff, pl)
	case pl.Phase == llmPhaseAssemble:
		rows, err := p.st.Read().LLMChunks(ctx, run.ID)
		if err != nil {
			return result{}, err
		}
		if len(rows) == 0 {
			return result{}, errPermanent("找不到這個步驟的 chunk 記錄")
		}
		var first prfChunkPlan
		if err := json.Unmarshal(rows[0].Plan, &first); err != nil {
			return result{}, errPermanent("chunk 的記錄不正確：" + err.Error())
		}
		b, err := p.prfPrepareWithGlossary(ctx, it, eff, first.Input, first.Glossary)
		if err != nil {
			return result{}, err
		}
		return p.prfAssemble(ctx, run, it, b, first.Targets, rows)
	default:
		return p.prfPlan(ctx, t, run, it, eff, pl.Chunks)
	}
}

func (p *Pipeline) prfPrepare(ctx context.Context, it store.Item, eff Effective, inputID string) (*prfBase, error) {
	return p.prfPrepareWithGlossary(ctx, it, eff, inputID, nil)
}

func (p *Pipeline) prfPrepareWithGlossary(ctx context.Context, it store.Item, eff Effective, inputID string, frozenGlossary []string) (*prfBase, error) {
	b := &prfBase{}
	var err error
	if b.cfg, err = eff.Stage(StageProofread); err != nil {
		return nil, err
	}
	if b.settings, err = eff.LLM(); err != nil {
		return nil, err
	}
	if b.extras, err = stageExtras(eff, StageProofread); err != nil {
		return nil, err
	}
	if b.prompt, err = p.stagePrompt(ctx, b.cfg); err != nil {
		return nil, err
	}
	b.reflect = extraBool(b.extras, "reflect", true)
	b.includeNonLLM = extraBool(b.extras, "include_non_llm", false)
	b.minSimilarity = extraFloat(b.extras, "min_similarity", llm.DefaultProofreadSimilarity)
	b.ratio = lengthRatio(b.extras)

	r := p.st.Read()
	if inputID != "" {
		b.sourceArt, err = r.Artifact(ctx, inputID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, errPermanent("輸入的字幕產出已不存在")
		}
		if err != nil {
			return nil, err
		}
	} else {
		art, found, err := translateSource(ctx, r, it.ID, "")
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, errPermanent(errNoSource.Error())
		}
		b.sourceArt = art
	}
	if b.sourceTr, err = p.readTranscriptArtifact(ctx, b.sourceArt); err != nil {
		if errors.Is(err, ErrCorruptArtifact) {
			return nil, errPermanent(err.Error())
		}
		return nil, err
	}
	b.sourceLang = b.sourceArt.Lang
	if b.sourceLang == "" {
		b.sourceLang = it.OriginalLang
	}
	b.draftArts, err = r.CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil {
		return nil, err
	}
	b.meta, b.chapters = llmMetadata(it)
	if sumCtx, serr := p.loadUpstreamSummary(ctx, r, it.ID); serr != nil {
		return nil, serr
	} else {
		b.meta.Summary = sumCtx
	}
	// plan_json 已凍結詞彙表時直接沿用，避免領取任務後詞彙表變動導致驗證與送出時不一致。
	if frozenGlossary != nil {
		b.glossary = slices.Clone(frozenGlossary)
	} else {
		terms, err := p.glossaryTerms(ctx, it, eff)
		if err != nil {
			return nil, err
		}
		b.glossary = glossaryForSource(terms, b.sourceLang, b.sourceTr.Cues)
	}
	return b, nil
}

func draftExecutorOf(a store.Artifact) string {
	var prov struct {
		Executor string `json:"executor"`
	}
	if json.Unmarshal(a.Provenance, &prov) == nil {
		return prov.Executor
	}
	return ""
}

func (p *Pipeline) prfTargets(ctx context.Context, b *prfBase) []prfTarget {
	// 同一語言有多筆歷史切換時取最後一筆現行 VariantTranslated。
	byLang := map[string]store.Artifact{}
	var order []string
	for _, a := range b.draftArts {
		if a.Kind != "transcript" || a.Variant != string(subtitle.VariantTranslated) {
			continue
		}
		if _, seen := byLang[a.Lang]; !seen {
			order = append(order, a.Lang)
		}
		byLang[a.Lang] = a
	}
	var targets []prfTarget
	for _, lang := range order {
		a := byLang[lang]
		exec := draftExecutorOf(a)
		if !b.includeNonLLM && (exec == ExecutorOpenCC || exec == executorPlatform) {
			continue
		}
		targets = append(targets, prfTarget{
			Lang: a.Lang, DraftID: a.ID, DraftSHA: a.SHA256, DraftExec: exec,
		})
	}
	return targets
}

func (p *Pipeline) prfJobFor(ctx context.Context, b *prfBase, tg prfTarget) (*prfJob, error) {
	var draftArt store.Artifact
	found := false
	for _, a := range b.draftArts {
		if a.ID == tg.DraftID {
			draftArt, found = a, true
			break
		}
	}
	if !found {
		var err error
		draftArt, err = p.st.Read().Artifact(ctx, tg.DraftID)
		if err != nil {
			return nil, errPermanent("初譯字幕產出已不存在")
		}
	}
	draftTr, err := p.readTranscriptArtifact(ctx, draftArt)
	if err != nil {
		if errors.Is(err, ErrCorruptArtifact) {
			return nil, errPermanent(err.Error())
		}
		return nil, err
	}
	if len(draftTr.Cues) != len(b.sourceTr.Cues) {
		return nil, errPermanent(fmt.Sprintf("%s 的初譯句數（%d）與原文（%d）不符，無法雙語校對", tg.Lang, len(draftTr.Cues), len(b.sourceTr.Cues)))
	}

	rules := llm.FilterGlossaryForTarget(b.glossary, tg.Lang)
	formatted := llm.FormatGlossaryRules(rules)
	opts := llm.ProofreadOptions{
		Source: b.sourceLang, Target: tg.Lang, Reflect: b.reflect, MinRatio: b.ratio[0], MaxRatio: b.ratio[1],
		MinSimilarity: b.minSimilarity, Glossary: formatted, GlossaryRules: rules,
	}
	spec := llm.ProofreadSpec(opts)

	cues := make([]llm.ProofreadCue, len(b.sourceTr.Cues))
	ctxCues := make([]llm.ProofreadContextCue, len(b.sourceTr.Cues))
	planCues := make([]llm.PlanCue, len(b.sourceTr.Cues))
	flattened := false
	for k, sc := range b.sourceTr.Cues {
		dc := draftTr.Cues[k]
		srcText := subtitle.JoinCueLines(sc.Text)
		draftText := subtitle.JoinCueLines(dc.Text)
		if srcText != sc.Text || draftText != dc.Text {
			flattened = true
		}
		cues[k] = llm.ProofreadCue{I: k + 1, Source: srcText, Draft: draftText}
		ctxCues[k] = llm.ProofreadContextCue{I: k + 1, Source: srcText, Text: draftText}
		planCues[k] = llm.PlanCue{Start: time.Duration(sc.StartMS) * time.Millisecond, Text: srcText + " " + draftText}
	}
	chunks := llm.PlanChunks(planCues, b.chapters, b.settings.Chunk)

	meta := b.meta
	meta.Glossary = formatted
	fixed, err := llm.BuildFixed(spec, b.prompt.Body, llm.TemplateVars{SourceLang: b.sourceLang, TargetLang: tg.Lang}, meta)
	if err != nil {
		return nil, errPermanent("prompt 無法渲染：" + err.Error())
	}
	fixedJSON, _ := json.Marshal(fixed)
	fixedSHA := sha256Hex(fixedJSON)
	params := map[string]any{
		"chunk": b.settings.Chunk, "glossary": formatted, "stage": b.extras, "target": tg.Lang,
		"reflect": b.reflect, "include_non_llm": b.includeNonLLM, "min_similarity": b.minSimilarity,
		"ratio": b.ratio, "draft_sha": tg.DraftSHA,
	}
	if b.reflect {
		// 區分過去捨棄 reflection 的快取產出與 chunk（讓同設定重跑時能重新產出 reflection）。
		params["reflect_output"] = true
	}
	if flattened {
		// 區分過去直接帶原始換行送進 LLM 的快取產出（如匯入的多行 edited 原文或多行初譯），
		// 同時不影響原本就是單行字幕的既有快取鍵。
		params["flattened_multiline_input"] = true
	}
	return &prfJob{
		target: tg, draftTr: draftTr, opts: opts, spec: spec, cues: cues, context: ctxCues,
		chunks: chunks, fixed: fixed, fixedSHA: fixedSHA, paramsSHA: paramsSHA(params),
	}, nil
}

func (j *prfJob) key(p *Pipeline, it store.Item, b *prfBase) string {
	return cacheKey{
		Item: it.ID, Stage: StageProofread, Impl: p.implVersion(StageProofread),
		Upstream: b.sourceArt.SHA256 + "+" + j.target.DraftSHA + "+" + j.fixedSHA,
		Provider: b.cfg.Provider, Model: b.cfg.Model, Prompt: b.prompt.SHA256, Params: j.paramsSHA,
	}.String() + "/" + j.target.Lang
}

func (j *prfJob) chunkInput(c llm.Chunk) llm.ChunkInput {
	in := llm.ChunkInput{
		Chunk: c, Chunks: len(j.chunks), ProofreadCues: j.cues[c.From-1 : c.To],
		ProofreadContext: []llm.ProofreadContextCue{},
	}
	if c.HasContext() {
		in.ProofreadContext = j.context[c.ContextFrom-1 : c.ContextTo]
	}
	return in
}

func (j *prfJob) chunkKey(impl int, b *prfBase, c llm.Chunk) (string, error) {
	in := j.chunkInput(c)
	data, err := llm.DataBlockProofread(c.Index, len(j.chunks), in.ProofreadContext, in.ProofreadCues)
	if err != nil {
		return "", err
	}
	return paramsSHA(map[string]any{
		"stage": StageProofread, "impl_version": impl, "provider": b.cfg.Provider, "model": b.cfg.Model,
		"fixed": j.fixedSHA, "params": j.paramsSHA, "data": data, "target": j.target.Lang,
	}), nil
}

func (p *Pipeline) prfPlan(ctx context.Context, t store.Task, run store.StageRun, it store.Item, eff Effective, force []int) (result, error) {
	// 恢復同一筆 blocked stage run（COST-R9）時，從既有 chunk 的 plan_json 還原凍結的 Input 與 Glossary，
	// 並重驗 Reuse 產出是否仍在且完好（NFR-REL-2）。
	existingList, err := p.st.Read().LLMChunks(ctx, run.ID)
	if err != nil {
		return result{}, err
	}
	if len(existingList) > 0 {
		return p.prfResumePlan(ctx, t, run, it, eff, force, existingList)
	}
	b, err := p.prfPrepare(ctx, it, eff, "")
	if err != nil {
		return result{}, err
	}
	targets := p.prfTargets(ctx, b)
	if len(targets) == 0 {
		return result{
			task: taskDone, advance: true,
			stage:     &store.StageResult{Executor: stageExecutor(run), ImplVersion: p.implVersion(StageProofread)},
			state:     skippedState(SkipNotApplicable),
			supersede: proofreadSupersede(removedProofreadLangs(b.draftArts, nil)),
		}, nil
	}

	impl := p.implVersion(StageProofread)
	offset := 0
	for i := range targets {
		tg := &targets[i]
		job, err := p.prfJobFor(ctx, b, *tg)
		if err != nil {
			return result{}, err
		}
		tg.Key = job.key(p, it, b)
		tg.Offset, tg.Chunks = offset, len(job.chunks)
		offset += len(job.chunks)
		if len(force) == 0 {
			tg.Reuse = p.currentProofread(b.draftArts, tg.Lang, tg.Key)
		}
	}

	existing, err := runChunks(ctx, p.st.Read(), run.ID)
	if err != nil {
		return result{}, err
	}
	var rows []store.LLMChunk
	var pending []int
	for i, tg := range targets {
		if tg.Reuse != "" {
			continue
		}
		job, err := p.prfJobFor(ctx, b, tg)
		if err != nil {
			return result{}, err
		}
		for _, c := range job.chunks {
			g := tg.Offset + c.Index
			if ex, ok := existing[g]; ok {
				if ex.Status == store.ChunkPending {
					pending = append(pending, g)
				}
				rows = append(rows, ex)
				continue
			}
			key, err := job.chunkKey(impl, b, c)
			if err != nil {
				return result{}, err
			}
			frozen := slices.Clone(b.glossary)
			if frozen == nil {
				frozen = []string{}
			}
			plan, err := json.Marshal(prfChunkPlan{Chunk: c, Chunks: len(job.chunks), Input: b.sourceArt.ID, Target: i, Targets: targets, Glossary: frozen})
			if err != nil {
				return result{}, err
			}
			row := store.LLMChunk{StageRunID: run.ID, Chunk: g, ItemID: it.ID, Stage: run.Stage, CacheKey: key, Status: store.ChunkPending, Plan: plan}
			if !slices.Contains(force, g) {
				if hit, err := p.st.Read().DoneLLMChunkByCacheKey(ctx, it.ID, run.Stage, key); err == nil {
					row.Status, row.Output, row.Reused = store.ChunkDone, hit.Output, true
				} else if !errors.Is(err, store.ErrNotFound) {
					return result{}, err
				}
			}
			if row.Status == store.ChunkPending {
				pending = append(pending, g)
			}
			rows = append(rows, row)
		}
	}
	insertRows := func(ctx context.Context, tx *store.Repo) error {
		for _, row := range rows {
			if _, ok := existing[row.Chunk]; ok {
				continue
			}
			if err := tx.InsertLLMChunk(ctx, row); err != nil {
				return err
			}
		}
		return nil
	}
	if len(pending) == 0 {
		res, err := p.prfAssemble(ctx, run, it, b, targets, rows)
		if err != nil {
			return result{}, err
		}
		if len(rows) > 0 {
			res.inTx = func(ctx context.Context, tx *store.Repo) (bool, error) { return false, insertRows(ctx, tx) }
		}
		return res, nil
	}
	return result{task: taskDone, keepState: true, inTx: func(ctx context.Context, tx *store.Repo) (bool, error) {
		if err := insertRows(ctx, tx); err != nil {
			return false, err
		}
		return p.insertChunkTasksTx(ctx, tx, run, eff, it.ID, t.Priority, pending, nil)
	}}, nil
}

// prfResumePlan 恢復 blocked 的 proofread stage run：保留凍結的 Input 與 Glossary，
// 並重驗 Reuse 產出是否仍在且完好（NFR-REL-2）；若有 Reuse 失效則補建該目標 chunk 並保留既有 chunk 狀態與結果。
func (p *Pipeline) prfResumePlan(ctx context.Context, t store.Task, run store.StageRun, it store.Item, eff Effective, force []int, existingList []store.LLMChunk) (result, error) {
	var first prfChunkPlan
	if err := json.Unmarshal(existingList[0].Plan, &first); err != nil {
		return result{}, errPermanent("chunk 的記錄不正確：" + err.Error())
	}
	b, err := p.prfPrepareWithGlossary(ctx, it, eff, first.Input, first.Glossary)
	if err != nil {
		return result{}, err
	}
	targets := slices.Clone(first.Targets)
	changed := false
	for i := range targets {
		if targets[i].Reuse != "" {
			targets[i].Reuse = p.currentProofread(b.draftArts, targets[i].Lang, targets[i].Key)
			if targets[i].Reuse == "" {
				changed = true
			}
		}
	}
	if !changed {
		var pending []int
		for _, row := range existingList {
			if row.Status == store.ChunkPending {
				pending = append(pending, row.Chunk)
			}
		}
		if len(pending) == 0 {
			return p.prfAssemble(ctx, run, it, b, first.Targets, existingList)
		}
		return result{task: taskDone, keepState: true, inTx: func(ctx context.Context, tx *store.Repo) (bool, error) {
			return p.insertChunkTasksTx(ctx, tx, run, eff, it.ID, t.Priority, pending, nil)
		}}, nil
	}

	oldByKey := make(map[langChunkKey]store.LLMChunk, len(existingList))
	for _, ex := range existingList {
		var op prfChunkPlan
		if err := json.Unmarshal(ex.Plan, &op); err != nil || op.Target < 0 || op.Target >= len(first.Targets) {
			continue
		}
		oldByKey[langChunkKey{lang: first.Targets[op.Target].Lang, chunk: op.Index}] = ex
	}
	impl := p.implVersion(StageProofread)
	offset := 0
	for i := range targets {
		tg := &targets[i]
		if tg.Reuse != "" {
			tg.Offset, tg.Chunks = 0, 0
			continue
		}
		job, err := p.prfJobFor(ctx, b, *tg)
		if err != nil {
			return result{}, err
		}
		tg.Offset, tg.Chunks = offset, len(job.chunks)
		offset += len(job.chunks)
	}
	frozen := slices.Clone(b.glossary)
	if frozen == nil {
		frozen = []string{}
	}
	var rows []store.LLMChunk
	var pending []int
	for i, tg := range targets {
		if tg.Reuse != "" {
			continue
		}
		job, err := p.prfJobFor(ctx, b, tg)
		if err != nil {
			return result{}, err
		}
		for _, c := range job.chunks {
			g := tg.Offset + c.Index
			plan, err := json.Marshal(prfChunkPlan{Chunk: c, Chunks: len(job.chunks), Input: b.sourceArt.ID, Target: i, Targets: targets, Glossary: frozen})
			if err != nil {
				return result{}, err
			}
			if ex, ok := oldByKey[langChunkKey{lang: tg.Lang, chunk: c.Index}]; ok {
				ex.Chunk = g
				ex.Plan = plan
				if ex.Status == store.ChunkPending {
					pending = append(pending, g)
				}
				rows = append(rows, ex)
				continue
			}
			key, err := job.chunkKey(impl, b, c)
			if err != nil {
				return result{}, err
			}
			row := store.LLMChunk{StageRunID: run.ID, Chunk: g, ItemID: it.ID, Stage: run.Stage, CacheKey: key, Status: store.ChunkPending, Plan: plan}
			if !slices.Contains(force, g) {
				if hit, err := p.st.Read().DoneLLMChunkByCacheKey(ctx, it.ID, run.Stage, key); err == nil {
					row.Status, row.Output, row.Reused = store.ChunkDone, hit.Output, true
				} else if !errors.Is(err, store.ErrNotFound) {
					return result{}, err
				}
			}
			if row.Status == store.ChunkPending {
				pending = append(pending, g)
			}
			rows = append(rows, row)
		}
	}
	if len(pending) == 0 {
		res, err := p.prfAssemble(ctx, run, it, b, targets, rows)
		if err != nil {
			return result{}, err
		}
		res.inTx = func(ctx context.Context, tx *store.Repo) (bool, error) {
			return false, tx.ReplaceLLMChunks(ctx, run.ID, rows)
		}
		return res, nil
	}
	return result{task: taskDone, keepState: true, inTx: func(ctx context.Context, tx *store.Repo) (bool, error) {
		if err := tx.ReplaceLLMChunks(ctx, run.ID, rows); err != nil {
			return false, err
		}
		return p.insertChunkTasksTx(ctx, tx, run, eff, it.ID, t.Priority, pending, nil)
	}}, nil
}

func (p *Pipeline) currentProofread(arts []store.Artifact, lang, key string) string {
	for _, a := range arts {
		if a.Kind != "transcript" || a.Variant != string(subtitle.VariantProofread) || a.Lang != lang {
			continue
		}
		var prov struct {
			CacheKey string `json:"cache_key"`
		}
		if json.Unmarshal(a.Provenance, &prov) == nil && prov.CacheKey == key {
			if _, err := readTranscript(p.dataDir, a.Path, a.SHA256); err == nil {
				return a.ID
			}
		}
	}
	return ""
}

// prfChunkWork 是一個 proofread chunk 任務送出之前算好的內容；一般 API（prfChunk）與 Batch API（submitBatch、
// finishBatch）共用。
type prfChunkWork struct {
	row  store.LLMChunk
	plan prfChunkPlan
	b    *prfBase
	job  *prfJob
}

// prfPrepareChunk 讀出 chunk 的記錄並組出校對的工作內容。chunk 已經有結果時 done 為 true（不再送出）。
func (p *Pipeline) prfPrepareChunk(ctx context.Context, r *store.Repo, t store.Task, run store.StageRun, it store.Item, eff Effective) (*prfChunkWork, bool, error) {
	row, err := r.LLMChunk(ctx, run.ID, *t.ChunkIndex)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, false, errPermanent(fmt.Sprintf("找不到 chunk %d 的記錄", *t.ChunkIndex))
		}
		return nil, false, err
	}
	if row.Status != store.ChunkPending {
		return nil, true, nil
	}
	var plan prfChunkPlan
	if err := json.Unmarshal(row.Plan, &plan); err != nil {
		return nil, false, errPermanent("chunk 的記錄不正確：" + err.Error())
	}
	if plan.Target < 0 || plan.Target >= len(plan.Targets) {
		return nil, false, errPermanent(fmt.Sprintf("chunk %d 的目標不正確", row.Chunk))
	}
	b, err := p.prfPrepareWithGlossary(ctx, it, eff, plan.Input, plan.Glossary)
	if err != nil {
		return nil, false, err
	}
	job, err := p.prfJobFor(ctx, b, plan.Targets[plan.Target])
	if err != nil {
		return nil, false, err
	}
	if plan.To > len(job.cues) || plan.From < 1 || plan.From > plan.To || plan.Chunks != len(job.chunks) {
		return nil, false, errPermanent(fmt.Sprintf("chunk %d 的範圍與輸入字幕不符", row.Chunk))
	}
	return &prfChunkWork{row: row, plan: plan, b: b, job: job}, false, nil
}

// runOptions 是這個 chunk 請求的 RunChunk 輸入（不含 Client 與 hook）；一般 API 與 Batch API 共用（BATCH-R2）。
// retry 非空時代表從 Batch API 驗證失敗改走一般 API，第一次請求即附上錯誤說明並扣減剩餘重試次數（LLM-R5）。
func (w *prfChunkWork) runOptions(retry string) llm.RunOptions {
	opts := llm.RunOptions{
		Spec:       w.job.spec,
		Model:      w.b.cfg.Model,
		Fixed:      w.job.fixed,
		Input:      w.job.chunkInput(w.plan.Chunk),
		MaxRetries: w.b.settings.MaxValidationRetries,
	}
	if retry != "" {
		opts.Retry, opts.MaxRetries = retry, max(opts.MaxRetries-1, 0)
	}
	return opts
}

func (w *prfChunkWork) batchWork() *batchWork {
	return &batchWork{provider: w.b.cfg.Provider, model: w.b.cfg.Model, opts: w.runOptions(""), prf: w}
}

// batchOutcome 在 Batch 結果通過驗證或重試額度已用盡時組出 chunk 結果；未通過驗證的句子退回初譯 Draft。
func (w *prfChunkWork) batchOutcome(out json.RawMessage, verr *llm.ValidationError, usage llm.Usage) (*store.ChunkResult, error) {
	res := llm.ChunkResult{Output: out}
	if out == nil {
		res.Fallback = verr
	}
	in := w.job.chunkInput(w.plan.Chunk)
	collected := collectProofreadChunk(w.job.opts, in.ProofreadCues, res)
	cr, err := trnChunkResult(collected, usage)
	if err != nil {
		return nil, err
	}
	return &cr, nil
}

func (p *Pipeline) prfChunk(ctx context.Context, t store.Task, run store.StageRun, it store.Item, eff Effective, pl llmPayload) (result, error) {
	if p.llm == nil {
		return result{}, errPermanent("沒有設定 LLM provider")
	}
	w, done, err := p.prfPrepareChunk(ctx, p.st.Read(), t, run, it, eff)
	if err != nil {
		return result{}, err
	}
	if done {
		return result{task: taskDone, keepState: true}, nil
	}
	if p.batchEligible(t, run, w.b.cfg, eff, pl) {
		if handled, err := p.submitBatch(ctx, t, run, it, w.batchWork()); handled || err != nil {
			return result{parked: err == nil}, err
		}
	}
	client, err := p.llm.Client(ctx, w.b.cfg.Provider)
	if err != nil {
		return result{}, err
	}
	m := p.newMeter(t, run, it, w.b.cfg.Provider, w.b.cfg.Model)
	retry := ""
	if pl.Batch != nil {
		retry = pl.Batch.Retry
	}
	opts := w.runOptions(retry)
	opts.Client = client
	opts.Timeout = p.chunkTimeout(t)
	opts.BeforeRequest = m.then(p.trnLimiter(w.b.cfg.Provider, false))
	opts.AfterRequest = m.afterFunc()
	res, err := llm.RunChunk(ctx, opts)
	if err != nil {
		return result{}, err
	}
	paidReturned(run.Stage)
	out := collectProofreadChunk(w.job.opts, opts.Input.ProofreadCues, res)
	cr, err := trnChunkResult(out, res.Usage)
	if err != nil {
		return result{}, err
	}
	if cr.Status == store.ChunkFallback {
		p.log.WarnContext(ctx, "校對驗證重試用盡，退回初譯", "item", it.ID, "chunk", w.row.Chunk, "reason", cr.Reason)
	}
	fb := pl.Batch
	return result{task: taskDone, keepState: true, afterCommit: paidLanded(run.Stage), inTx: func(ctx context.Context, tx *store.Repo) (bool, error) {
		if fb != nil {
			// 來源紀錄的 mode 與 fallback_reason（BATCH-R8）。
			if err := tx.SetLLMChunkBatch(ctx, run.ID, w.row.Chunk, fb.record()); err != nil {
				return false, err
			}
		}
		return finishChunkTx(ctx, tx, it.ID, run, t.Priority, w.row.Chunk, cr)
	}}, nil
}

// collectProofreadChunk 收集校對輸出；重試用盡時只退回未通過的句子至該句初譯 Draft。
func collectProofreadChunk(opts llm.ProofreadOptions, sent []llm.ProofreadCue, res llm.ChunkResult) trnChunkOutput {
	raw := res.Output
	if raw == nil && res.Fallback != nil {
		raw = res.Fallback.Output
	}
	var got []llm.Cue
	if raw != nil {
		got, _ = llm.DecodeCues(raw)
	}
	out := trnChunkOutput{Cues: make([]trnCueOut, len(sent))}
	for k, sc := range sent {
		if len(got) != len(sent) || got[k].I != sc.I {
			reason := llm.ReasonSchema
			if res.Fallback != nil {
				reason = res.Fallback.Reason
			}
			out.Cues[k] = trnCueOut{I: sc.I, Text: sc.Draft, Reason: reason}
			continue
		}
		if res.Output == nil {
			if reason, _ := opts.CheckUnit(sc.Source, sc.Draft, got[k].Text); reason != "" {
				out.Cues[k] = trnCueOut{I: sc.I, Text: sc.Draft, Reason: reason}
				continue
			}
		}
		out.Cues[k] = trnCueOut{I: sc.I, Text: got[k].Text, Reflection: got[k].Reflection}
	}
	return out
}

func (p *Pipeline) prfAssemble(ctx context.Context, run store.StageRun, it store.Item, b *prfBase, targets []prfTarget, rows []store.LLMChunk) (result, error) {
	impl := p.implVersion(StageProofread)
	stage := &store.StageResult{Executor: stageExecutor(run), ImplVersion: impl}
	var outs []*store.NewArtifact
	discard := func() {
		for _, a := range outs {
			p.discardArtifactFile(ctx, a)
		}
	}
	keys := make([]string, 0, len(targets))
	clean := true
	firstReuse := ""
	notice := "" // BATCH-R11 的提醒
	for _, tg := range targets {
		keys = append(keys, tg.Key)
		if tg.Reuse != "" {
			if firstReuse == "" {
				firstReuse = tg.Reuse
			}
			continue
		}
		art, fellBack, hasAgent, n, err := p.prfAssembleTarget(ctx, it, b, tg, rows)
		if err != nil {
			discard()
			return result{}, err
		}
		if notice == "" {
			notice = n
		}
		if fellBack || hasAgent {
			clean = false
		}
		outs = append(outs, art)
	}
	if clean {
		stage.CacheKey = paramsSHA(keys)
	}
	res := result{
		task:      taskDone,
		advance:   true,
		stage:     stage,
		state:     store.StageState{Status: store.StatusDone, Message: notice},
		supersede: proofreadSupersede(removedProofreadLangs(b.draftArts, targets)),
	}
	if len(outs) == 0 {
		stage.ArtifactID = firstReuse
		return res, nil
	}
	res.artifacts = outs
	return res, nil
}

func (p *Pipeline) prfAssembleTarget(ctx context.Context, it store.Item, b *prfBase, tg prfTarget, rows []store.LLMChunk) (art *store.NewArtifact, fellBack, hasAgent bool, notice string, err error) {
	job, err := p.prfJobFor(ctx, b, tg)
	if err != nil {
		return nil, false, false, "", err
	}
	if len(job.chunks) != tg.Chunks {
		return nil, false, false, "", errPermanent(fmt.Sprintf("%s 的校對切分結果有 %d 個 chunk，記錄有 %d 個", tg.Lang, len(job.chunks), tg.Chunks))
	}
	viaBatch := false
	texts := make([]*trnCueOut, len(job.draftTr.Cues))
	chunkOf := make([]int, len(job.draftTr.Cues))
	records := make([]chunkRecord, 0, tg.Chunks)
	var agentRows []store.LLMChunk // Agent 提交的 chunk（AGT-R10）
	apiChunks := 0                 // 這次由 provider 產生的 chunk
	for _, c := range job.chunks {
		g := tg.Offset + c.Index
		i := slices.IndexFunc(rows, func(r store.LLMChunk) bool { return r.Chunk == g })
		if i < 0 {
			return nil, false, false, "", errPermanent(fmt.Sprintf("找不到 chunk %d 的記錄", g))
		}
		row := rows[i]
		if row.Status != store.ChunkDone && row.Status != store.ChunkFallback {
			return nil, false, false, "", errPermanent(fmt.Sprintf("chunk %d 還沒有結果", g))
		}
		var out trnChunkOutput
		if err := json.Unmarshal(row.Output, &out); err != nil {
			return nil, false, false, "", errPermanent(fmt.Sprintf("chunk %d 的輸出不正確：%v", g, err))
		}
		for _, cue := range out.Cues {
			k := cue.I - 1
			if k < 0 || k >= len(texts) {
				return nil, false, false, "", errPermanent(fmt.Sprintf("chunk %d 的輸出有不存在的第 %d 句", g, cue.I))
			}
			if texts[k] == nil {
				cp := cue
				texts[k], chunkOf[k] = &cp, c.Index
			}
		}
		rec := chunkRecord{Chunk: c.Index, Cues: [2]int{c.From, c.To}, Reused: row.Reused}
		if c.HasContext() {
			rec.Context = &[2]int{c.ContextFrom, c.ContextTo}
		}
		if !row.Reused && len(row.Usage) > 0 {
			_ = json.Unmarshal(row.Usage, &rec.Usage)
		}
		via, n := rec.applyBatch(row)
		viaBatch = viaBatch || via
		if notice == "" {
			notice = n
		}
		if row.Status == store.ChunkDone && row.Executor == ExecutorAgent {
			rec.Executor, rec.Agent, rec.ModelReported = ExecutorAgent, row.Agent, row.ModelReported
			agentRows = append(agentRows, row)
		} else if !row.Reused && row.Executor != ExecutorAgent && (row.Status == store.ChunkDone || row.Status == store.ChunkFallback) {
			apiChunks++
		}
		records = append(records, rec)
	}
	limit := llm.ReadingSpeedLimit(tg.Lang)
	cues := make([]subtitle.Cue, len(job.draftTr.Cues))
	fallbacks, warnings := []trnRecord{}, []trnRecord{}
	for k, c := range job.draftTr.Cues {
		if texts[k] == nil {
			return nil, false, false, "", errPermanent(fmt.Sprintf("%s 的校對結果缺少第 %d 句", tg.Lang, k+1))
		}
		out := texts[k]
		cues[k] = subtitle.Cue{Index: c.Index, StartMS: c.StartMS, EndMS: c.EndMS, Text: out.Text, Timing: c.Timing, Speaker: c.Speaker, Reflection: out.Reflection}
		if out.Reason != "" {
			fallbacks = append(fallbacks, trnRecord{Cue: k + 1, Reason: out.Reason, Chunk: chunkOf[k]})
			continue
		}
		if dur := c.EndMS - c.StartMS; dur > 0 {
			cps := float64(llm.ReadingChars(out.Text)) * 1000 / float64(dur)
			if cps > limit {
				v := float64(int(cps*10+0.5)) / 10
				warnings = append(warnings, trnRecord{Cue: k + 1, Reason: llm.ReasonReadingSpeed, CPS: &v})
			}
		}
	}
	fields := map[string]any{
		"stage": StageProofread, "impl_version": p.implVersion(StageProofread),
		"executor": ExecutorAPI, "provider": b.cfg.Provider, "model": b.cfg.Model,
		"prompt":        map[string]any{"id": b.prompt.ID, "version": b.prompt.Version, "sha256": b.prompt.SHA256},
		"params_sha256": job.paramsSHA, "reflect": b.reflect, "source_lang": b.sourceLang, "target": tg.Lang,
		"chunks": records, "fallbacks": fallbacks, "warnings": warnings,
		"derived_from": []map[string]string{
			{"artifact": b.sourceArt.ID, "variant": b.sourceArt.Variant, "sha256": b.sourceArt.SHA256},
			{"artifact": tg.DraftID, "variant": string(subtitle.VariantTranslated), "sha256": tg.DraftSHA},
		},
	}
	if len(agentRows) > 0 {
		agentProvenance(fields, agentRows, apiChunks > 0)
	}
	if viaBatch {
		fields["batch"] = true
	}
	if len(fallbacks) == 0 && len(agentRows) == 0 {
		// 有退回或 Agent 提交的校對不寫快取鍵：下一次重跑要重新送出（LLM-R8、AGT-R10）。
		fields["cache_key"] = tg.Key
	}
	prov, err := p.provenance(fields, nil)
	if err != nil {
		return nil, false, false, "", err
	}
	art, err = p.writeCuesArtifact(ctx, it.ID, subtitle.Transcript{
		Lang: tg.Lang, Variant: subtitle.VariantProofread, Speakers: job.draftTr.Speakers, Cues: cues,
	}, []string{b.sourceArt.ID, tg.DraftID}, prov)
	return art, len(fallbacks) > 0, len(agentRows) > 0, notice, err
}

func proofreadSupersede(langs []string) *supersedeSet {
	if len(langs) == 0 {
		return nil
	}
	return &supersedeSet{Kind: "transcript", Variant: string(subtitle.VariantProofread), Langs: langs}
}

func removedProofreadLangs(arts []store.Artifact, keep []prfTarget) []string {
	wanted := map[string]bool{}
	for _, t := range keep {
		wanted[t.Lang] = true
	}
	var removed []string
	for _, a := range arts {
		if a.Kind == "transcript" && a.Variant == string(subtitle.VariantProofread) && !wanted[a.Lang] && !slices.Contains(removed, a.Lang) {
			removed = append(removed, a.Lang)
		}
	}
	return removed
}
