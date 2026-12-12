package sqlite

import (
	"context"
	"testing"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/hub/hubstore"
	"github.com/cxyfer/notesteme/internal/hub/hubstore/storetest"
)

// TestDiffSQLiteDeterminism 以差分測試驗證 SQLite hubstore 在隨機序列下具完全決定性。
func TestDiffSQLiteDeterminism(t *testing.T) {
	open := func(t *testing.T, clk clock.Clock) hubstore.Store {
		s, err := Open(context.Background(), t.TempDir(), clk)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	storetest.RunDifferential(t, open, open)
}
