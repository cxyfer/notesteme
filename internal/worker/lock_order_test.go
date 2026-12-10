package worker

import (
	"context"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/queue"
)

func TestLockOrderGuardAllowsValidHierarchy(t *testing.T) {
	w := &Worker{running: map[queue.ResourceClass]int{}, active: map[string]*activeTask{}}

	// 合法順序：periodicMu -> roundMu -> mu（對應 runPeriodic 內呼叫 Cancel）
	w.lockPeriodic()
	w.lockRound()
	w.lockMu()
	w.unlockMu()
	w.unlockRound()
	w.unlockPeriodic()

	// 合法順序：先取得並釋放 roundMu，再等 periodicMu（對應 StopClaiming）
	w.lockRound()
	w.unlockRound()
	w.lockPeriodic()
	w.unlockPeriodic()

	// 驗證解鎖後狀態已清除（不會誤判下一輪）
	if len(w.locks.held) != 0 {
		t.Fatalf("解鎖後殘留鎖追蹤狀態：%v", w.locks.held)
	}
}

func TestLockOrderGuardCatchesViolations(t *testing.T) {
	cases := []struct {
		name string
		run  func(w *Worker)
	}{
		{
			name: "roundMu_then_periodicMu",
			run: func(w *Worker) {
				w.lockRound()
				defer w.unlockRound()
				w.lockPeriodic()
			},
		},
		{
			name: "mu_then_roundMu",
			run: func(w *Worker) {
				w.lockMu()
				defer w.unlockMu()
				w.lockRound()
			},
		},
		{
			name: "mu_then_periodicMu",
			run: func(w *Worker) {
				w.lockMu()
				defer w.unlockMu()
				w.lockPeriodic()
			},
		},
		{
			name: "reentrant_roundMu",
			run: func(w *Worker) {
				w.lockRound()
				defer w.unlockRound()
				w.lockRound()
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &Worker{running: map[queue.ResourceClass]int{}, active: map[string]*activeTask{}}
			var recovered any
			func() {
				defer func() { recovered = recover() }()
				tc.run(w)
			}()
			if recovered == nil {
				t.Fatalf("%s 預期觸發鎖序不變量 panic，卻未觸發", tc.name)
			}
			msg, _ := recovered.(string)
			if !strings.Contains(msg, "worker.lock_order.violation") {
				t.Fatalf("panic 訊息 = %v，預期含 worker.lock_order.violation", recovered)
			}
		})
	}
}

func TestPeriodicCancelFollowsLockOrder(t *testing.T) {
	// 確認在 runPeriodic 執行中（持 periodicMu）重入呼叫 Cancel（取 roundMu -> mu）不會違反鎖序。
	w := &Worker{running: map[queue.ResourceClass]int{}, active: map[string]*activeTask{}}
	w.lockPeriodic()
	defer w.unlockPeriodic()
	if err := w.Cancel(context.Background(), []string{"nonexistent"}); err != nil {
		t.Fatalf("Cancel = %v", err)
	}
}
