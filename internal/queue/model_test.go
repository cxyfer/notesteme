package queue

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/store"
)

type modelTaskState int

const (
	mPending modelTaskState = iota
	mClaimed
	mDone
	mFailed
)

type modelTask struct {
	id         string
	stageRunID string
	class      ResourceClass
	priority   Priority
	state      modelTaskState
	owner      string
	leaseToken string
	leaseUntil time.Time
	notBefore  *time.Time
}

type queueMachine struct {
	ctx        context.Context
	st         *store.Store
	clk        *clock.Fake
	q          *Queue
	itemID     string
	snapID     string
	seq        int
	tasks      map[string]*modelTask
	limits     map[ResourceClass]int
	pausedAll  bool
	pausedCls  map[ResourceClass]bool
	allClasses []ResourceClass
}

func newQueueMachine(outer *testing.T, t *rapid.T) *queueMachine {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 12, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, outer.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	outer.Cleanup(func() { _ = st.Close() })

	var itemID, snapID string
	if err := st.Tx(ctx, func(r *store.Repo) error {
		it, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{Platform: "youtube", ExternalID: "model-item", URL: "https://example.test/v"})
		if err != nil {
			return err
		}
		itemID = it.ID
		snapID, err = r.EnsureSnapshot(ctx, "model-sha", "{}")
		return err
	}); err != nil {
		t.Fatal(err)
	}

	q := New(st, clk, "w-primary")
	if err := q.Control().Load(ctx); err != nil {
		t.Fatal(err)
	}
	limits := map[ResourceClass]int{}
	allClasses := append(append([]ResourceClass(nil), Classes...), ResourceLocal)
	for _, c := range allClasses {
		limits[c] = q.Control().Limit(c)
	}
	return &queueMachine{
		ctx:        ctx,
		st:         st,
		clk:        clk,
		q:          q,
		itemID:     itemID,
		snapID:     snapID,
		tasks:      map[string]*modelTask{},
		limits:     limits,
		pausedCls:  map[ResourceClass]bool{},
		allClasses: allClasses,
	}
}

func (m *queueMachine) runningCounts() map[ResourceClass]int {
	counts := map[ResourceClass]int{}
	for _, tk := range m.tasks {
		if tk.state == mClaimed && tk.owner == m.q.Owner() {
			counts[tk.class]++
		}
	}
	return counts
}

func (m *queueMachine) Enqueue(t *rapid.T) {
	class := rapid.SampledFrom(m.allClasses).Draw(t, "class")
	prio := rapid.SampledFrom([]Priority{PriorityBackfill, PrioritySubscription, PriorityManual}).Draw(t, "priority")
	m.seq++
	stageName := fmt.Sprintf("stage-%d", m.seq)
	var tk store.Task
	var srID string
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		sr, err := r.InsertStageRun(m.ctx, store.NewStageRun{
			ItemID: m.itemID, Stage: stageName, Status: store.StatusPending, ConfigSnapshotID: m.snapID,
		})
		if err != nil {
			return err
		}
		srID = sr.ID
		tk, err = r.InsertTask(m.ctx, store.NewTask{
			StageRunID: sr.ID, Kind: stageName, Executor: ExecutorBuiltin, ResourceClass: class, Priority: prio,
		})
		return err
	}); err != nil {
		t.Fatalf("Enqueue 失敗：%v", err)
	}
	m.tasks[tk.ID] = &modelTask{
		id: tk.ID, stageRunID: srID, class: class, priority: prio, state: mPending,
	}
}

func (m *queueMachine) SetLimit(t *rapid.T) {
	class := rapid.SampledFrom(Classes).Draw(t, "class")
	limit := rapid.IntRange(1, 4).Draw(t, "limit")
	if err := m.q.Control().SetLimits(m.ctx, map[ResourceClass]int{class: limit}); err != nil {
		t.Fatalf("SetLimits(%s, %d)：%v", class, limit, err)
	}
	m.limits[class] = limit
}

func (m *queueMachine) TogglePauseAll(t *rapid.T) {
	pause := rapid.Bool().Draw(t, "pause")
	if pause {
		if err := m.q.Control().Pause(m.ctx, ""); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := m.q.Control().Resume(m.ctx, ""); err != nil {
			t.Fatal(err)
		}
	}
	m.pausedAll = pause
}

func (m *queueMachine) TogglePauseClass(t *rapid.T) {
	class := rapid.SampledFrom(Classes).Draw(t, "class")
	pause := rapid.Bool().Draw(t, "pause")
	if pause {
		if err := m.q.Control().Pause(m.ctx, class); err != nil {
			t.Fatal(err)
		}
	} else {
		if err := m.q.Control().Resume(m.ctx, class); err != nil {
			t.Fatal(err)
		}
	}
	m.pausedCls[class] = pause
}

func (m *queueMachine) ClaimFree(t *rapid.T) {
	running := m.runningCounts()
	got, err := m.q.ClaimFree(m.ctx, running)
	if err != nil {
		t.Fatalf("ClaimFree 失敗：%v", err)
	}
	if m.pausedAll && len(got) > 0 {
		t.Fatalf("全域暫停時不該領取任何任務，卻領到 %d 筆", len(got))
	}
	perClass := map[ResourceClass]int{}
	for _, tk := range got {
		perClass[tk.ResourceClass]++
		if m.pausedCls[tk.ResourceClass] {
			t.Fatalf("類別 %s 暫停中卻被領取任務 %s", tk.ResourceClass, tk.ID)
		}
		mt, ok := m.tasks[tk.ID]
		if !ok {
			t.Fatalf("領取到模型未知的任務 %s", tk.ID)
		}
		if mt.state != mPending {
			t.Fatalf("任務 %s 狀態應為 pending，實際為 %v", tk.ID, mt.state)
		}
		if tk.LeaseToken == "" || tk.LeaseUntil == nil {
			t.Fatalf("領取的任務 %s 缺少租約資訊", tk.ID)
		}
		mt.state = mClaimed
		mt.owner = m.q.Owner()
		mt.leaseToken = tk.LeaseToken
		mt.leaseUntil = *tk.LeaseUntil
	}
	for class, n := range perClass {
		maxAllowed := max(m.limits[class]-running[class], 0)
		if n > maxAllowed {
			t.Fatalf("類別 %s 領取 %d 筆超過空位上限 %d（limit=%d, running=%d）", class, n, maxAllowed, m.limits[class], running[class])
		}
	}
}

func (m *queueMachine) CompleteClaimed(t *rapid.T) {
	var claimed []*modelTask
	for _, tk := range m.tasks {
		if tk.state == mClaimed {
			claimed = append(claimed, tk)
		}
	}
	if len(claimed) == 0 {
		return
	}
	tk := rapid.SampledFrom(claimed).Draw(t, "claimed")
	// 先驗證錯誤的 leaseToken 不會誤標記為完成（stale fencing）。
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return r.CompleteTask(m.ctx, tk.id, "wrong-lease-token")
	}); err == nil {
		t.Fatalf("使用錯誤 leaseToken 完成任務 %s 應該失敗", tk.id)
	}
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return r.CompleteTask(m.ctx, tk.id, tk.leaseToken)
	}); err != nil {
		t.Fatalf("使用正確 leaseToken 完成任務 %s 失敗：%v", tk.id, err)
	}
	tk.state = mDone
	tk.leaseToken = ""
}

func (m *queueMachine) FailOrRequeueClaimed(t *rapid.T) {
	var claimed []*modelTask
	for _, tk := range m.tasks {
		if tk.state == mClaimed {
			claimed = append(claimed, tk)
		}
	}
	if len(claimed) == 0 {
		return
	}
	tk := rapid.SampledFrom(claimed).Draw(t, "claimed")
	requeue := rapid.Bool().Draw(t, "requeue")
	if requeue {
		nb := m.clk.Now().Add(2 * time.Minute)
		if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
			return r.RequeueTask(m.ctx, tk.id, tk.leaseToken, &nb, true)
		}); err != nil {
			t.Fatalf("RequeueTask 失敗：%v", err)
		}
		tk.state = mPending
		tk.owner = ""
		tk.leaseToken = ""
		tk.notBefore = &nb
	} else {
		if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
			return r.FailTask(m.ctx, tk.id, tk.leaseToken)
		}); err != nil {
			t.Fatalf("FailTask 失敗：%v", err)
		}
		tk.state = mFailed
		tk.leaseToken = ""
	}
}

func (m *queueMachine) AdvanceClock(t *rapid.T) {
	mins := rapid.IntRange(1, 15).Draw(t, "minutes")
	m.clk.Advance(time.Duration(mins) * time.Minute)
}

func (m *queueMachine) RecoverStale(t *rapid.T) {
	now := m.clk.Now()
	released, err := m.q.RecoverStale(m.ctx)
	if err != nil {
		t.Fatalf("RecoverStale 失敗：%v", err)
	}
	wantReleased := 0
	for _, tk := range m.tasks {
		if tk.state == mClaimed && (tk.owner != m.q.Owner() || !tk.leaseUntil.After(now)) {
			wantReleased++
			tk.state = mPending
			tk.owner = ""
			tk.leaseToken = ""
			tk.notBefore = nil
		}
	}
	if released != wantReleased {
		t.Fatalf("RecoverStale 回傳釋放 %d 筆，模型預期 %d 筆", released, wantReleased)
	}
}

func (m *queueMachine) ReleaseOwned(t *rapid.T) {
	released, err := m.q.ReleaseOwned(m.ctx)
	if err != nil {
		t.Fatalf("ReleaseOwned 失敗：%v", err)
	}
	wantReleased := 0
	for _, tk := range m.tasks {
		if tk.state == mClaimed && tk.owner == m.q.Owner() {
			wantReleased++
			tk.state = mPending
			tk.owner = ""
			tk.leaseToken = ""
			tk.notBefore = nil
		}
	}
	if released != wantReleased {
		t.Fatalf("ReleaseOwned 回傳釋放 %d 筆，模型預期 %d 筆", released, wantReleased)
	}
}

func (m *queueMachine) Check(t *rapid.T) {
	r := m.st.Read()
	var wantPending, wantClaimed, wantDone, wantFailed int
	for _, tk := range m.tasks {
		switch tk.state {
		case mPending:
			wantPending++
		case mClaimed:
			wantClaimed++
		case mDone:
			wantDone++
		case mFailed:
			wantFailed++
		}
	}
	gotPending, err := r.CountTasks(m.ctx, store.TaskPending)
	if err != nil {
		t.Fatal(err)
	}
	gotClaimed, err := r.CountTasks(m.ctx, store.TaskLeased)
	if err != nil {
		t.Fatal(err)
	}
	gotDone, err := r.CountTasks(m.ctx, store.TaskDone)
	if err != nil {
		t.Fatal(err)
	}
	gotFailed, err := r.CountTasks(m.ctx, store.TaskFailed)
	if err != nil {
		t.Fatal(err)
	}
	if gotPending != wantPending || gotClaimed != wantClaimed || gotDone != wantDone || gotFailed != wantFailed {
		t.Fatalf("任務狀態計數漂移：DB(pending=%d, claimed=%d, done=%d, failed=%d) != model(%d, %d, %d, %d)",
			gotPending, gotClaimed, gotDone, gotFailed, wantPending, wantClaimed, wantDone, wantFailed)
	}
	// 守恆不變量：全部任務總數永不增減。
	if gotPending+gotClaimed+gotDone+gotFailed != len(m.tasks) {
		t.Fatalf("任務總數不守恆：%d != %d", gotPending+gotClaimed+gotDone+gotFailed, len(m.tasks))
	}
}

// TestModelQueueLeaseAndControl 以狀態機屬性測試驗證佇列租約、並行上限、暫停與故障復原不變量。
func TestModelQueueLeaseAndControl(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		m := newQueueMachine(t, rt)
		rt.Repeat(rapid.StateMachineActions(m))
	})
}
