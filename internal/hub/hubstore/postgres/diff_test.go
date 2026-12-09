package postgres

import (
	"context"
	"testing"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/hub/hubstore"
	"github.com/cxyfer/notesteme/internal/hub/hubstore/sqlite"
	"github.com/cxyfer/notesteme/internal/hub/hubstore/storetest"
)

// TestDiffSQLiteVsPostgres 在設定 NOTESTEME_TEST_POSTGRES_DSN 時以差分測試驗證 SQLite 與 Postgres 行為完全等價。
func TestDiffSQLiteVsPostgres(t *testing.T) {
	testDSN(t)
	openSQLite := func(t *testing.T, clk clock.Clock) hubstore.Store {
		s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	openPG := func(t *testing.T, clk clock.Clock) hubstore.Store {
		return openFresh(t, clk)
	}
	storetest.RunDifferential(t, openSQLite, openPG)
}
