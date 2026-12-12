package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/store"
)

// 本檔將 formal/pipeline_protocol.qnt 驗證通過的核心協定軌跡重播至真實 Go 實作（store + queue + cost），
// 驗證程式碼與形式化模型不變量一致（Model-to-Code Trace Conformance）。

type conformanceEnv struct {
	ctx    context.Context
	st     *store.Store
	clk    *clock.Fake
	q      *queue.Queue
	cost   *cost.Service
	itemID string
	snapID string
}

func newConformanceEnv(t *testing.T) *conformanceEnv {
	t.Helper()
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	var itemID, snapID string
	if err := st.Tx(ctx, func(r *store.Repo) error {
		it, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: "formalConf1", URL: "https://www.youtube.com/watch?v=formalConf1",
		})
		if err != nil {
			return err
		}
		itemID = it.ID
		snapID, err = r.EnsureSnapshot(ctx, "formal-sha", "{}")
		if err != nil {
			return err
		}
		for _, unit := range []cost.Unit{cost.UnitInputMTok, cost.UnitOutputMTok} {
			if err := r.UpsertPriceOverride(ctx, store.PriceOverride{
				Provider: "anthropic", Model: "formal-model", UnitType: string(unit), USDPerUnit: 5.0, CheckedAt: clk.Now(),
			}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	q := queue.New(st, clk, "worker-A")
	if err := q.Control().Load(ctx); err != nil {
		t.Fatal(err)
	}
	cs := cost.New(clk, nil, cost.Options{Estimates: map[string]float64{StageCorrect: 0.20}})
	b, errs := cost.ParseBudget(map[string]any{"monthly_usd": 1.00, "timezone": "UTC"})
	if len(errs) > 0 {
		t.Fatalf("ParseBudget：%v", errs)
	}
	if err := st.Tx(ctx, func(r *store.Repo) error { return cs.SetBudget(ctx, r, b) }); err != nil {
		t.Fatal(err)
	}

	return &conformanceEnv{ctx: ctx, st: st, clk: clk, q: q, cost: cs, itemID: itemID, snapID: snapID}
}

// 對應 formal/pipeline_protocol.qnt::crashAndRecoverTest：
// Claim -> Reserve -> 租約過期（模擬 worker kill -9）-> RecoverStale 釋放租約並同交易清除孤兒預留。
func TestFormalConformance_CrashAndRecoverCleansOrphanReservation(t *testing.T) {
	env := newConformanceEnv(t)
	var sr store.StageRun
	var tk store.Task
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		var err error
		sr, err = r.InsertStageRun(env.ctx, store.NewStageRun{
			ItemID: env.itemID, Stage: StageCorrect, Status: store.StatusPending, ConfigSnapshotID: env.snapID,
		})
		if err != nil {
			return err
		}
		tk, err = r.InsertTask(env.ctx, store.NewTask{
			StageRunID: sr.ID, Kind: StageCorrect, Executor: queue.ExecutorBuiltin, ResourceClass: queue.ResourceLLM, Priority: queue.PriorityManual,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	claimed, err := env.q.ClaimFree(env.ctx, map[queue.ResourceClass]int{})
	if err != nil || len(claimed) != 1 || claimed[0].ID != tk.ID {
		t.Fatalf("ClaimFree = %+v, %v", claimed, err)
	}

	// 在持有有效租約下預留預算。
	call := cost.Call{ItemID: env.itemID, StageRunID: sr.ID, TaskID: tk.ID, Stage: StageCorrect, Provider: "anthropic", Model: "formal-model"}
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		_, err := env.cost.Reserve(env.ctx, r, call)
		return err
	}); err != nil {
		t.Fatalf("Reserve：%v", err)
	}

	// 模擬程序崩潰：時間推進超過租約期限後，新 worker 啟動執行 RecoverStale。
	env.clk.Advance(queue.DefaultLease + time.Minute)
	qRestarted := queue.New(env.st, env.clk, "worker-B")
	released, err := qRestarted.RecoverStale(env.ctx)
	if err != nil || released != 1 {
		t.Fatalf("RecoverStale = %d, %v，預期釋放 1 筆", released, err)
	}

	// invBudgetConservation：孤兒預留必須隨 RecoverStale 歸零，actual 仍為 0。
	b, err := env.cost.Budget(env.ctx, env.st.Read())
	if err != nil {
		t.Fatal(err)
	}
	mt, err := env.cost.Month(env.ctx, env.st.Read(), b, env.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if mt.Reserved != 0 || mt.Actual != 0 {
		t.Fatalf("崩潰恢復後帳務未歸零：actual=%d reserved=%d", mt.Actual, mt.Reserved)
	}
}

// 對應 formal/pipeline_protocol.qnt::rerunFencingAndPinGCTest：
// 1. 舊世代租約在 Rerun 取消後無法再以舊 leaseToken 完成（invNoStaleWrite）；
// 2. 重複結算具冪等性且預算上限不被突破（invNoDoubleSpendAfterLanded + invBudgetConservation）；
// 3. pinned 產出在多輪重跑與 GC 後永遠存活且保持唯一 current（invPinnedArtifactSafe）。
func TestFormalConformance_RerunFencingIdempotentSettleAndPinGC(t *testing.T) {
	env := newConformanceEnv(t)

	// 世代 1：建立並領取任務，接著使用者觸發 Rerun（取消世代 1、建立世代 2）。
	var sr1, sr2 store.StageRun
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		var err error
		sr1, err = r.InsertStageRun(env.ctx, store.NewStageRun{
			ItemID: env.itemID, Stage: StageCorrect, Status: store.StatusPending, ConfigSnapshotID: env.snapID,
		})
		if err != nil {
			return err
		}
		_, err = r.InsertTask(env.ctx, store.NewTask{
			StageRunID: sr1.ID, Kind: StageCorrect, Executor: queue.ExecutorBuiltin, ResourceClass: queue.ResourceLLM, Priority: queue.PriorityManual,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	claimed1, err := env.q.ClaimFree(env.ctx, map[queue.ResourceClass]int{})
	if err != nil || len(claimed1) != 1 {
		t.Fatalf("Claim gen1：%v (%d)", err, len(claimed1))
	}
	staleToken := claimed1[0].LeaseToken

	// Rerun：取消世代 1 任務並建立世代 2。
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		if _, err := r.CancelStageRunTasks(env.ctx, sr1.ID); err != nil {
			return err
		}
		if err := r.SetStageState(env.ctx, sr1.ID, store.StageSkipped(SkipCancelled)); err != nil {
			return err
		}
		var err error
		sr2, err = r.InsertStageRun(env.ctx, store.NewStageRun{
			ItemID: env.itemID, Stage: StageCorrect, Status: store.StatusPending, ConfigSnapshotID: env.snapID,
		})
		if err != nil {
			return err
		}
		_, err = r.InsertTask(env.ctx, store.NewTask{
			StageRunID: sr2.ID, Kind: StageCorrect, Executor: queue.ExecutorBuiltin, ResourceClass: queue.ResourceLLM, Priority: queue.PriorityManual,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	// invNoStaleWrite：舊世代以過期租約嘗試 CompleteTask 必須被拒絕。
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		return r.CompleteTask(env.ctx, claimed1[0].ID, staleToken)
	}); err == nil {
		t.Fatal("過期世代的 CompleteTask 應該失敗，避免覆蓋新世代")
	}

	// invNoDoubleSpendAfterLanded：世代 2 預留後重複結算兩次，只計入一次實付。
	claimed2, err := env.q.ClaimFree(env.ctx, map[queue.ResourceClass]int{})
	if err != nil || len(claimed2) != 1 {
		t.Fatalf("Claim gen2：%v (%d)", err, len(claimed2))
	}
	call2 := cost.Call{ItemID: env.itemID, StageRunID: sr2.ID, TaskID: claimed2[0].ID, Stage: StageCorrect, Provider: "anthropic", Model: "formal-model"}
	var res2 cost.Reservation
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		var err error
		res2, err = env.cost.Reserve(env.ctx, r, call2)
		return err
	}); err != nil {
		t.Fatalf("Reserve gen2：%v", err)
	}
	usd := 0.25
	usage := cost.Usage{Outcome: cost.OutcomeOK, ProviderUSD: &usd}
	for range 2 {
		if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
			return env.cost.Settle(env.ctx, r, res2, call2, usage)
		}); err != nil {
			t.Fatalf("Settle gen2：%v", err)
		}
	}
	b, _ := env.cost.Budget(env.ctx, env.st.Read())
	mt, _ := env.cost.Month(env.ctx, env.st.Read(), b, env.clk.Now())
	if mt.Actual != 250_000 || mt.Reserved != 0 {
		t.Fatalf("重複結算導致金額不正確：actual=%d reserved=%d（預期 250000 / 0）", mt.Actual, mt.Reserved)
	}

	// invPinnedArtifactSafe：寫入 4 版產出、Pin 第 1 版、GC 僅留 1 版，第 1 版必保留且第 4 版為唯一 current。
	var ids []string
	for i := 1; i <= 4; i++ {
		id := fmt.Sprintf("conf-art-%d", i)
		ids = append(ids, id)
		if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
			_, err := r.InsertArtifact(env.ctx, store.NewArtifact{
				ID: id, ItemID: env.itemID, Kind: "transcript", Variant: "corrected", Lang: "zh-Hant-TW",
				Format: "cues-json", Path: fmt.Sprintf("items/%s/%s.json", env.itemID, id),
				SHA256: fmt.Sprintf("%064x", i), Size: 64, Provenance: json.RawMessage(`{"stage":"correct"}`),
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.st.Tx(env.ctx, func(r *store.Repo) error {
		if err := r.PinArtifact(env.ctx, ids[0]); err != nil {
			return err
		}
		_, err := r.PurgeOldArtifacts(env.ctx, env.itemID, "transcript", "corrected", "zh-Hant-TW", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	versions, err := env.st.Read().ArtifactGroupVersions(env.ctx, env.itemID, "transcript", "corrected", "zh-Hant-TW")
	if err != nil {
		t.Fatal(err)
	}
	foundPinned := false
	currentIDs := []string{}
	for _, v := range versions {
		if v.ID == ids[0] {
			foundPinned = true
		}
		if v.SupersededBy == "" {
			currentIDs = append(currentIDs, v.ID)
		}
	}
	if !foundPinned {
		t.Fatalf("pinned 產出 %s 遭 GC 誤刪！剩餘：%#v", ids[0], versions)
	}
	if len(currentIDs) != 1 || currentIDs[0] != ids[3] {
		t.Fatalf("current 版本應唯一且為 %s，實際為 %v", ids[3], currentIDs)
	}
}
