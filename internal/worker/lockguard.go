package worker

import (
	"bytes"
	"context"
	"runtime"
	"strconv"
	"sync"

	"github.com/cxyfer/notesteme/internal/invariant"
)

// lockRank 定義 Worker 內部三把鎖的嚴格偏序（對應 formal/pipeline_protocol.qnt 的鎖階層不變量）：
//
//	periodicMu (1) < roundMu (2) < mu (3)
//
// 合法取得順序只允許嚴格遞增（例如 runPeriodic 持 periodicMu 呼叫 Cancel 取 roundMu，
// 再取 mu 查 active；StopClaiming 先取並釋放 roundMu 之後才等 periodicMu）。
// 反向或重入會形成死結風險，在測試與 -tags=invariant_panic 下於阻塞前即刻攔截。
type lockRank uint8

const (
	rankPeriodic lockRank = 1
	rankRound    lockRank = 2
	rankMu       lockRank = 3
)

func (r lockRank) String() string {
	switch r {
	case rankPeriodic:
		return "periodicMu"
	case rankRound:
		return "roundMu"
	case rankMu:
		return "mu"
	default:
		return "unknown"
	}
}

// lockGuard 在嚴格模式（測試／invariant_panic）下追蹤每個 goroutine 持有的 Worker 鎖集合；
// 正式編譯時 invariant.Strict() 為 false，完全零額外開銷。
type lockGuard struct {
	stateMu sync.Mutex
	held    map[uint64]uint8 // goroutine ID -> 已持有鎖的位元遮罩
}

func (g *lockGuard) beforeLock(rank lockRank) {
	if !invariant.Strict() {
		return
	}
	gid := currentGoroutineID()
	g.stateMu.Lock()
	mask := g.held[gid]
	g.stateMu.Unlock()

	// 若該 goroutine 已持有任何層級 >= rank 的鎖（含重入同一把鎖），立即回報違規。
	var violation lockRank
	for r := rank; r <= rankMu; r++ {
		if mask&(1<<r) != 0 {
			violation = r
			break
		}
	}
	invariant.Check(
		context.Background(),
		violation == 0,
		"worker.lock_order.violation",
		"違反 Worker 鎖定順序（periodicMu < roundMu < mu）",
		"holding", violation.String(),
		"requesting", rank.String(),
	)
}

func (g *lockGuard) afterLock(rank lockRank) {
	if !invariant.Strict() {
		return
	}
	gid := currentGoroutineID()
	g.stateMu.Lock()
	if g.held == nil {
		g.held = map[uint64]uint8{}
	}
	g.held[gid] |= 1 << rank
	g.stateMu.Unlock()
}

func (g *lockGuard) beforeUnlock(rank lockRank) {
	if !invariant.Strict() {
		return
	}
	gid := currentGoroutineID()
	g.stateMu.Lock()
	if g.held != nil {
		next := g.held[gid] &^ (1 << rank)
		if next == 0 {
			delete(g.held, gid)
		} else {
			g.held[gid] = next
		}
	}
	g.stateMu.Unlock()
}

// currentGoroutineID 僅在測試／invariant_panic 嚴格模式下從 runtime.Stack 首行解析 goroutine ID。
func currentGoroutineID() uint64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	// 格式固定為 "goroutine <id> [...]"
	fields := bytes.Fields(buf[:n])
	if len(fields) < 2 {
		return 0
	}
	id, err := strconv.ParseUint(string(fields[1]), 10, 64)
	if err != nil {
		return 0
	}
	return id
}

func (w *Worker) lockPeriodic() {
	w.locks.beforeLock(rankPeriodic)
	w.periodicMu.Lock()
	w.locks.afterLock(rankPeriodic)
}

func (w *Worker) unlockPeriodic() {
	w.locks.beforeUnlock(rankPeriodic)
	w.periodicMu.Unlock()
}

func (w *Worker) lockRound() {
	w.locks.beforeLock(rankRound)
	w.roundMu.Lock()
	w.locks.afterLock(rankRound)
}

func (w *Worker) unlockRound() {
	w.locks.beforeUnlock(rankRound)
	w.roundMu.Unlock()
}

func (w *Worker) lockMu() {
	w.locks.beforeLock(rankMu)
	w.mu.Lock()
	w.locks.afterLock(rankMu)
}

func (w *Worker) unlockMu() {
	w.locks.beforeUnlock(rankMu)
	w.mu.Unlock()
}
