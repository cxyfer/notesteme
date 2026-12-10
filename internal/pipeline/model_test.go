package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/store"
)

type pipelineModel struct {
	ctx       context.Context
	st        *store.Store
	clk       *clock.Fake
	itemID    string
	snapID    string
	seq       int
	pinned    map[string]bool
	artifacts map[string]bool // 仍存在於 DB 的 artifact ID
	stageRuns map[string]store.StageRun
}

func newPipelineModel(outer *testing.T, t *rapid.T) *pipelineModel {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, outer.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	outer.Cleanup(func() { _ = st.Close() })

	var itemID, snapID string
	if err := st.Tx(ctx, func(r *store.Repo) error {
		it, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: "pipeModel01", URL: "https://www.youtube.com/watch?v=pipeModel01",
		})
		if err != nil {
			return err
		}
		itemID = it.ID
		snapID, err = r.EnsureSnapshot(ctx, "pipe-model-sha", "{}")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	return &pipelineModel{
		ctx:       ctx,
		st:        st,
		clk:       clk,
		itemID:    itemID,
		snapID:    snapID,
		pinned:    map[string]bool{},
		artifacts: map[string]bool{},
		stageRuns: map[string]store.StageRun{},
	}
}

func (m *pipelineModel) ProduceArtifactVersion(t *rapid.T) {
	m.seq++
	id := fmt.Sprintf("art-%d", m.seq)
	sha := fmt.Sprintf("%064x", m.seq)
	var art store.Artifact
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		var err error
		art, err = r.InsertArtifact(m.ctx, store.NewArtifact{
			ID: id, ItemID: m.itemID, Kind: "transcript", Variant: "translated", Lang: "zh-Hant-TW",
			Format: "cues-json", Path: fmt.Sprintf("items/%s/v%d.json", m.itemID, m.seq),
			SHA256: sha, Size: 128, Provenance: json.RawMessage(`{"stage":"translate"}`),
		})
		return err
	}); err != nil {
		t.Fatalf("InsertArtifact：%v", err)
	}
	m.artifacts[art.ID] = true
}

func (m *pipelineModel) PinRandomArtifact(t *rapid.T) {
	if len(m.artifacts) == 0 {
		return
	}
	ids := make([]string, 0, len(m.artifacts))
	for id := range m.artifacts {
		ids = append(ids, id)
	}
	id := rapid.SampledFrom(ids).Draw(t, "pinID")
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return r.PinArtifact(m.ctx, id)
	}); err != nil {
		t.Fatalf("PinArtifact：%v", err)
	}
	m.pinned[id] = true
}

func (m *pipelineModel) RestoreRandomArtifact(t *rapid.T) {
	if len(m.artifacts) == 0 {
		return
	}
	ids := make([]string, 0, len(m.artifacts))
	for id := range m.artifacts {
		ids = append(ids, id)
	}
	id := rapid.SampledFrom(ids).Draw(t, "restoreID")
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return r.RestoreArtifact(m.ctx, id)
	}); err != nil {
		t.Fatalf("RestoreArtifact：%v", err)
	}
}

func (m *pipelineModel) PurgeOldVersions(t *rapid.T) {
	keep := rapid.IntRange(1, 3).Draw(t, "keep")
	var purged []store.Artifact
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		var err error
		purged, err = r.PurgeOldArtifacts(m.ctx, m.itemID, "transcript", "translated", "zh-Hant-TW", keep)
		return err
	}); err != nil {
		t.Fatalf("PurgeOldArtifacts：%v", err)
	}
	for _, p := range purged {
		if m.pinned[p.ID] {
			t.Fatalf("不變量違反：已 pinned 的產出 %s 被 PurgeOldArtifacts 刪除了", p.ID)
		}
		delete(m.artifacts, p.ID)
	}
}

func (m *pipelineModel) AdvanceOrRerunStage(t *rapid.T) {
	stage := rapid.SampledFrom([]string{StageMetadata, StageTranscript, StageNormalize, StageTranslate}).Draw(t, "stage")
	var sr store.StageRun
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		// 先取消同步驟未完成的舊任務，再建立新世代的 stage_run 與 task。
		if prev, ok := m.stageRuns[stage]; ok {
			if _, err := r.CancelStageRunTasks(m.ctx, prev.ID); err != nil {
				return err
			}
			if prev.Status == store.StatusPending || prev.Status == store.StatusRunning {
				if err := r.SetStageState(m.ctx, prev.ID, store.StageSkipped(SkipCancelled)); err != nil {
					return err
				}
			}
		}
		var err error
		sr, err = r.InsertStageRun(m.ctx, store.NewStageRun{
			ItemID: m.itemID, Stage: stage, Status: store.StatusPending, ConfigSnapshotID: m.snapID,
		})
		if err != nil {
			return err
		}
		_, err = r.InsertTask(m.ctx, store.NewTask{
			StageRunID: sr.ID, Kind: stage, Executor: queue.ExecutorBuiltin, ResourceClass: queue.ResourceLocal, Priority: queue.PriorityManual,
		})
		return err
	}); err != nil {
		t.Fatalf("AdvanceOrRerunStage：%v", err)
	}
	m.stageRuns[stage] = sr
}

func (m *pipelineModel) TransitionStageState(t *rapid.T) {
	if len(m.stageRuns) == 0 {
		return
	}
	stages := make([]string, 0, len(m.stageRuns))
	for s := range m.stageRuns {
		stages = append(stages, s)
	}
	stage := rapid.SampledFrom(stages).Draw(t, "stage")
	sr := m.stageRuns[stage]

	choice := rapid.IntRange(0, 4).Draw(t, "stateChoice")
	var st store.StageState
	switch choice {
	case 0:
		st = store.StageDone()
	case 1:
		st = store.StageSkipped(SkipOff)
	case 2:
		st = store.StageWaiting("rate_limit", "稍後重試", nil)
	case 3:
		st = store.StageBlocked("budget", "budget", "budget_blocked", "超過預算", []string{"調整預算"}, "")
	default:
		st = store.StageFailed("permanent", "執行失敗", nil, "")
	}
	if err := st.Validate(); err != nil {
		t.Fatalf("建構子產出的 StageState 應必合法：%v", err)
	}
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return r.SetStageState(m.ctx, sr.ID, st)
	}); err != nil {
		t.Fatalf("SetStageState：%v", err)
	}
	sr.Status = st.Status
	m.stageRuns[stage] = sr
}

func (m *pipelineModel) Check(t *rapid.T) {
	r := m.st.Read()
	versions, err := r.ArtifactGroupVersions(m.ctx, m.itemID, "transcript", "translated", "zh-Hant-TW")
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]bool{}
	currentCount := 0
	for _, v := range versions {
		present[v.ID] = true
		if v.SupersededBy == "" {
			currentCount++
		}
	}
	// 不變量 1：每個 artifact 群組最多只有 1 個 current 版本（若群組非空則恰有 1 個）。
	if len(versions) > 0 && currentCount != 1 {
		t.Fatalf("artifact 群組 current 數量 = %d，預期恰為 1（總版本 %d）", currentCount, len(versions))
	}
	// 不變量 2：所有 pinned 產出永遠存在，絕不被 GC 誤刪。
	for id := range m.pinned {
		if !present[id] {
			t.Fatalf("pinned 產出 %s 遺失", id)
		}
	}
	// 不變量 3：所有 stage_runs 的 status 都是合法集合內的值。
	runs, err := r.StageRunsByItem(m.ctx, m.itemID)
	if err != nil {
		t.Fatal(err)
	}
	for _, run := range runs {
		if !store.ValidStageStatus(run.Status) {
			t.Fatalf("stage_run %s 出現非法 status %q", run.ID, run.Status)
		}
	}
}

// TestModelStageLifecycleAndPinning 以狀態機驗證產出版本唯一 current、pinned 永不被 GC 誤刪與 stage_run 狀態合法性。
func TestModelStageLifecycleAndPinning(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		m := newPipelineModel(t, rt)
		rt.Repeat(rapid.StateMachineActions(m))
	})
}
