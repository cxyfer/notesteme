package cost

import (
	"context"
	"math"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/store"
)

type modelRes struct {
	res      Reservation
	itemID   string
	monthKey string
	estimate Micro
}

type costMachine struct {
	ctx           context.Context
	st            *store.Store
	clk           *clock.Fake
	svc           *Service
	items         []string
	monthlyCap    *Micro
	perItemCap    *Micro
	warnAt        int
	reserved      map[string]*modelRes
	monthActual   map[string]Micro
	monthReserved map[string]Micro
	itemActual    map[string]Micro
	itemReserved  map[string]Micro
	estPerCall    Micro
}

func newCostMachine(outer *testing.T, t *rapid.T) *costMachine {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC))
	st, err := store.Open(ctx, outer.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	outer.Cleanup(func() { _ = st.Close() })

	est := Micro(100_000) // $0.10 per reservation
	svc := New(clk, nil, Options{
		Estimates: map[string]float64{"correct": 0.10},
	})
	// 設定測試用單價覆寫，使有預算限制時 Reserve 通過 COST-R7 單價檢查。
	for _, unit := range []Unit{UnitInputMTok, UnitOutputMTok} {
		if err := st.Write().UpsertPriceOverride(ctx, store.PriceOverride{
			Provider: "anthropic", Model: "test-model", UnitType: string(unit), USDPerUnit: 5.0, CheckedAt: clk.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	items := make([]string, 3)
	for i := range items {
		it, _, err := st.Write().InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: string(rune('a'+i)) + "1234567890", URL: "https://example.test/v",
		})
		if err != nil {
			t.Fatal(err)
		}
		items[i] = it.ID
	}

	return &costMachine{
		ctx:           ctx,
		st:            st,
		clk:           clk,
		svc:           svc,
		items:         items,
		warnAt:        80,
		reserved:      map[string]*modelRes{},
		monthActual:   map[string]Micro{},
		monthReserved: map[string]Micro{},
		itemActual:    map[string]Micro{},
		itemReserved:  map[string]Micro{},
		estPerCall:    est,
	}
}

func (m *costMachine) curMonth() string {
	_, _, label := MonthOf(m.clk.Now(), time.UTC)
	return label
}

func (m *costMachine) SetBudget(t *rapid.T) {
	body := map[string]any{"timezone": "UTC", "warn_at_percent": float64(rapid.IntRange(50, 100).Draw(t, "warn"))}
	var newMonthly, newPerItem *Micro
	if rapid.Bool().Draw(t, "hasMonthly") {
		v := Micro(rapid.Int64Range(0, 10).Draw(t, "monthlySlots") * 100_000)
		newMonthly = &v
		body["monthly_usd"] = v.USD()
	} else {
		body["monthly_usd"] = nil
	}
	if rapid.Bool().Draw(t, "hasPerItem") {
		v := Micro(rapid.Int64Range(0, 5).Draw(t, "itemSlots") * 100_000)
		newPerItem = &v
		body["per_item_usd"] = v.USD()
	} else {
		body["per_item_usd"] = nil
	}
	b, errs := ParseBudget(body)
	if len(errs) > 0 {
		t.Fatalf("ParseBudget 失敗：%v", errs)
	}
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return m.svc.SetBudget(m.ctx, r, b)
	}); err != nil {
		t.Fatalf("SetBudget 失敗：%v", err)
	}
	m.monthlyCap = newMonthly
	m.perItemCap = newPerItem
	m.warnAt = b.WarnAt
}

func (m *costMachine) Reserve(t *rapid.T) {
	itemID := rapid.SampledFrom(m.items).Draw(t, "item")
	mk := m.curMonth()
	call := Call{
		ItemID:   itemID,
		Stage:    "correct",
		Provider: "anthropic",
		Model:    "test-model",
	}
	// 檢查預期是否超額。
	expectBlocked := false
	if m.monthlyCap != nil {
		if m.monthActual[mk]+m.monthReserved[mk]+m.estPerCall > *m.monthlyCap {
			expectBlocked = true
		}
	}
	if m.perItemCap != nil {
		if m.itemActual[itemID]+m.itemReserved[itemID]+m.estPerCall > *m.perItemCap {
			expectBlocked = true
		}
	}

	var res Reservation
	err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		var rerr error
		res, rerr = m.svc.Reserve(m.ctx, r, call)
		return rerr
	})
	if expectBlocked {
		if !IsBudgetBlocked(err) {
			t.Fatalf("預期 budget_blocked，實際 err=%v", err)
		}
		return
	}
	if err != nil {
		t.Fatalf("未超額卻 Reserve 失敗：%v", err)
	}
	if res.Estimate != m.estPerCall {
		t.Fatalf("Estimate=%d != %d", res.Estimate, m.estPerCall)
	}
	m.reserved[res.ID] = &modelRes{res: res, itemID: itemID, monthKey: mk, estimate: res.Estimate}
	m.monthReserved[mk] += res.Estimate
	m.itemReserved[itemID] += res.Estimate
}

func (m *costMachine) Settle(t *rapid.T) {
	if len(m.reserved) == 0 {
		return
	}
	ids := make([]string, 0, len(m.reserved))
	for id := range m.reserved {
		ids = append(ids, id)
	}
	id := rapid.SampledFrom(ids).Draw(t, "resID")
	mr := m.reserved[id]
	actualMicro := Micro(rapid.Int64Range(0, 250_000).Draw(t, "actualMicro"))
	usd := actualMicro.USD()
	call := Call{ItemID: mr.itemID, Stage: "correct", Provider: "anthropic", Model: "test-model"}
	usage := Usage{Outcome: OutcomeOK, ProviderUSD: &usd}

	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return m.svc.Settle(m.ctx, r, mr.res, call, usage)
	}); err != nil {
		t.Fatalf("Settle 失敗：%v", err)
	}
	// 重複結算必須冪等，不重複計費。
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		return m.svc.Settle(m.ctx, r, mr.res, call, usage)
	}); err != nil {
		t.Fatalf("重複 Settle 不應失敗：%v", err)
	}

	delete(m.reserved, id)
	m.monthReserved[mr.monthKey] -= mr.estimate
	m.itemReserved[mr.itemID] -= mr.estimate
	m.monthActual[mr.monthKey] += actualMicro
	m.itemActual[mr.itemID] += actualMicro
}

func (m *costMachine) Release(t *rapid.T) {
	if len(m.reserved) == 0 {
		return
	}
	ids := make([]string, 0, len(m.reserved))
	for id := range m.reserved {
		ids = append(ids, id)
	}
	id := rapid.SampledFrom(ids).Draw(t, "resID")
	mr := m.reserved[id]
	var deleted bool
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		var err error
		deleted, err = r.DeleteCostReservation(m.ctx, id)
		return err
	}); err != nil {
		t.Fatalf("DeleteCostReservation 失敗：%v", err)
	}
	if !deleted {
		t.Fatalf("預期刪除預留 %s，但回傳 false", id)
	}
	delete(m.reserved, id)
	m.monthReserved[mr.monthKey] -= mr.estimate
	m.itemReserved[mr.itemID] -= mr.estimate
}

func (m *costMachine) OrphanCleanup(t *rapid.T) {
	// 本模型中預留沒有關聯執行中 task_id，全部都會被視為孤兒預留清除，而 actual 不受影響。
	var removed int
	if err := m.st.Tx(m.ctx, func(r *store.Repo) error {
		var err error
		removed, err = r.DeleteOrphanReservations(m.ctx)
		return err
	}); err != nil {
		t.Fatalf("DeleteOrphanReservations 失敗：%v", err)
	}
	if removed != len(m.reserved) {
		t.Fatalf("孤兒預留清除數 %d != 模型 %d", removed, len(m.reserved))
	}
	for id, mr := range m.reserved {
		m.monthReserved[mr.monthKey] -= mr.estimate
		m.itemReserved[mr.itemID] -= mr.estimate
		delete(m.reserved, id)
	}
}

func (m *costMachine) AdvanceMonth(t *rapid.T) {
	next := NextMonthStart(m.clk.Now(), time.UTC).Add(time.Hour)
	m.clk.Advance(next.Sub(m.clk.Now()))
}

func (m *costMachine) Check(t *rapid.T) {
	r := m.st.Read()
	b, err := m.svc.Budget(m.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	mk := m.curMonth()
	mt, err := m.svc.Month(m.ctx, r, b, m.clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if mt.Actual < 0 || mt.Reserved < 0 {
		t.Fatalf("本月金額出現負數：actual=%d, reserved=%d", mt.Actual, mt.Reserved)
	}
	if mt.Actual != m.monthActual[mk] || mt.Reserved != m.monthReserved[mk] {
		t.Fatalf("本月帳務不守恆(%s)：DB(actual=%d, reserved=%d) != model(%d, %d)",
			mk, mt.Actual, mt.Reserved, m.monthActual[mk], m.monthReserved[mk])
	}
	// 檢驗 BudgetView 剩餘金額與計算公式一致。
	view, err := m.svc.View(m.ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if m.monthlyCap != nil {
		wantLeft := max(*m.monthlyCap-mt.Total(), 0).USD()
		if view.RemainingUSD == nil || math.Abs(*view.RemainingUSD-wantLeft) > 1e-9 {
			t.Fatalf("RemainingUSD=%v != %v", view.RemainingUSD, wantLeft)
		}
	}
	// 檢驗每部影音的累計（actual + reserved）守恆。
	for _, id := range m.items {
		got, err := r.SumItemCostMicros(m.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want := int64(m.itemActual[id] + m.itemReserved[id])
		if got != want {
			t.Fatalf("影音 %s 成本不守恆：DB=%d != model=%d", id, got, want)
		}
	}
}

// TestModelBudgetAndReservations 以狀態機屬性測試驗證月預算、單部上限、預留結算冪等性、孤兒清理與跨月守恆。
func TestModelBudgetAndReservations(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		m := newCostMachine(t, rt)
		rt.Repeat(rapid.StateMachineActions(m))
	})
}
