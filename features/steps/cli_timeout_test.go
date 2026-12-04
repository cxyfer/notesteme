package steps

import (
	"strings"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/store"
)

// 獨立模式的 --wait 在等 fake clock（沒有人推進它）時會永遠不結束：
// ownerRuns 要在真實時間的上限之後讓步驟失敗並說明原因，而不是卡住整個套件。
func TestOwnerRunsFailsWhenCLIDoesNotFinish(t *testing.T) {
	s := newTestScenario(t)
	// 先在逾時計時之外暖機測試範本資料庫（internal/store/template.go）：
	// 若本測試是該 shard 第一個開啟 DB 的測試，-race 下首次套用全部 migration
	// 會以 context.Background() 執行，容易在 CI 負載下吃掉 500ms cliTimeout 與 15s 逾時上限。
	warm, err := store.Open(t.Context(), t.TempDir(), s.World.Clock)
	if err != nil {
		t.Fatalf("暖機測試範本資料庫失敗：%v", err)
	}
	if err := warm.Close(); err != nil {
		t.Fatalf("關閉暖機資料庫失敗：%v", err)
	}

	old := cliTimeout
	cliTimeout = 500 * time.Millisecond
	t.Cleanup(func() { cliTimeout = old })
	// 直播中的影片：metadata 為 waiting，--wait 要等 fake clock 走到下一次檢查。
	s.World.Video("abc123xxxxx").LiveStatus = "is_live"
	if err := s.World.SyncTools(); err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		done <- s.ownerRuns(`notesteme ingest https://www.youtube.com/watch?v=abc123xxxxx --wait --timeout 1h`)
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "CLI 在") || !strings.Contains(err.Error(), "沒有結束，可能是 --wait 在等 fake clock") {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("ownerRuns 沒有在逾時後結束")
	}
}

// 正常結束的指令不受逾時影響。
func TestOwnerRunsWithinTimeoutSucceeds(t *testing.T) {
	s := newTestScenario(t)
	if err := s.ownerRuns(`notesteme items ls --json`); err != nil {
		t.Fatalf("ownerRuns：%v", err)
	}
}
