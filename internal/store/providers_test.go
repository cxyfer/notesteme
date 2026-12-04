package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/cxyfer/notesteme/internal/clock"
	"github.com/cxyfer/notesteme/internal/secrets"
	"github.com/cxyfer/notesteme/internal/sqlitedb"
	"github.com/cxyfer/notesteme/internal/store"
)

func openProvidersStore(t *testing.T) (*store.Store, string, *clock.Fake) {
	t.Helper()
	dir := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	st, err := store.Open(context.Background(), dir, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st, dir, clk
}

// 驗證 00040 CHECK 約束、CRUD 與單調版本遞增。
func TestAPIProvidersAndModelScopesChecks(t *testing.T) {
	ctx := context.Background()
	st, dir, _ := openProvidersStore(t)

	// 建立 LLM provider 與 scope
	err := st.Tx(ctx, func(r *store.Repo) error {
		if err := r.InsertAPIProvider(ctx, store.APIProvider{
			ID:      "openrouter",
			Kind:    "llm",
			Type:    "openai",
			BaseURL: "https://openrouter.ai/api/v1",
			RPM:     60,
			TPM:     100000,
			Version: 1,
		}); err != nil {
			return err
		}
		return r.UpsertProviderModelScope(ctx, "database", "llm", "openrouter", []store.ProviderModelEntry{
			{ID: "gpt-4.1", DisplayName: "GPT 4.1"},
		}, 1)
	})
	if err != nil {
		t.Fatalf("insert valid provider/scope: %v", err)
	}

	// 驗證跨欄位 CHECK（直接 SQL 嘗試繞過 Go 檢查）
	rawDB, err := sqlitedb.Open(filepath.Join(dir, store.DBFileName), false)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	badSQLs := []struct {
		name string
		sql  string
	}{
		{"command type forbidden", `INSERT INTO api_providers(id,kind,type,base_url,rpm,tpm,default_model,version,created_at,updated_at) VALUES('c1','llm','command','',0,0,'',1,1000,1000)`},
		{"llm with asr type", `INSERT INTO api_providers(id,kind,type,base_url,rpm,tpm,default_model,version,created_at,updated_at) VALUES('b1','llm','mistral','',0,0,'',1,1000,1000)`},
		{"llm with default_model", `INSERT INTO api_providers(id,kind,type,base_url,rpm,tpm,default_model,version,created_at,updated_at) VALUES('b2','llm','openai','',0,0,'whisper-1',1,1000,1000)`},
		{"asr with rpm>0", `INSERT INTO api_providers(id,kind,type,base_url,rpm,tpm,default_model,version,created_at,updated_at) VALUES('b3','asr','mistral','',10,0,'',1,1000,1000)`},
		{"version 0", `INSERT INTO api_providers(id,kind,type,base_url,rpm,tpm,default_model,version,created_at,updated_at) VALUES('b4','llm','openai','',0,0,'',0,1000,1000)`},
		{"scope empty array forbidden", `INSERT INTO provider_model_scopes(source,kind,provider_id,enabled_models_json,version,updated_at) VALUES('builtin','llm','openai','[]',1,1000)`},
		{"scope non-array json forbidden", `INSERT INTO provider_model_scopes(source,kind,provider_id,enabled_models_json,version,updated_at) VALUES('builtin','llm','openai','{"id":"a"}',1,1000)`},
		{"scope invalid source", `INSERT INTO provider_model_scopes(source,kind,provider_id,enabled_models_json,version,updated_at) VALUES('env','llm','openai',NULL,1,1000)`},
		{"scope version 0", `INSERT INTO provider_model_scopes(source,kind,provider_id,enabled_models_json,version,updated_at) VALUES('builtin','llm','openai',NULL,0,1000)`},
	}
	for _, tc := range badSQLs {
		if _, err := rawDB.ExecContext(ctx, tc.sql); err == nil {
			t.Errorf("CHECK 約束未擋下 %s", tc.name)
		}
	}

	// NULL scope 合法（代表 unrestricted）
	if _, err := rawDB.ExecContext(ctx, `INSERT INTO provider_model_scopes(source,kind,provider_id,enabled_models_json,version,updated_at) VALUES('builtin','llm','openai',NULL,1,1000)`); err != nil {
		t.Fatalf("NULL enabled_models_json 應允許：%v", err)
	}
}

// 驗證 ItemsOverridingProvider 含底線 _ 不誤匹配且排除軟刪影音，以及 OpenBatchesByProvider 涵蓋 submitted/cancelling。
func TestItemsOverridingProviderAndOpenBatches(t *testing.T) {
	ctx := context.Background()
	st, dir, clk := openProvidersStore(t)

	var idAB string
	mkItem := func(extID, overrides string, deleted bool) string {
		t.Helper()
		var itemID string
		err := st.Tx(ctx, func(r *store.Repo) error {
			it, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
				Platform:   "youtube",
				ExternalID: extID,
				URL:        "https://example.com/" + extID,
				Overrides:  json.RawMessage(overrides),
				UntilStage: "publish",
			})
			if err != nil {
				return err
			}
			itemID = it.ID
			if deleted {
				if _, _, err := r.TrashItem(ctx, it.ID); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return itemID
	}
	idAB = mkItem("ab123456789", `{"stages":{"correct":{"provider":"a_b"}}}`, false)
	_ = mkItem("ax123456789", `{"stages":{"correct":{"provider":"axb"}}}`, false)
	_ = mkItem("dl123456789", `{"stages":{"correct":{"provider":"a_b"}}}`, true)

	got, err := st.Read().ItemsOverridingProvider(ctx, "a_b")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != idAB {
		t.Fatalf("ItemsOverridingProvider(a_b) = %+v，預期僅含 %s（不誤匹配 axb 或軟刪影音）", got, idAB)
	}

	// OpenBatchesByProvider：submitted 與 cancelling 納入，ended 排除
	rawDB, err := sqlitedb.Open(filepath.Join(dir, store.DBFileName), false)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	now := clk.Now()
	err = st.Tx(ctx, func(r *store.Repo) error {
		for _, id := range []string{"b-sub", "b-can", "b-end"} {
			if err := r.InsertBatch(ctx, store.Batch{
				ID:          id,
				Provider:    "openrouter",
				Model:       "gpt-4.1",
				SubmittedAt: now,
				DeadlineAt:  now.Add(24 * time.Hour),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE batches SET state = 'cancelling' WHERE id = 'b-can'`); err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.ExecContext(ctx, `UPDATE batches SET state = 'completed' WHERE id = 'b-end'`); err != nil {
		t.Fatal(err)
	}
	batches, err := st.Read().OpenBatchesByProvider(ctx, "openrouter")
	if err != nil {
		t.Fatal(err)
	}
	if len(batches) != 2 {
		t.Fatalf("OpenBatchesByProvider = %+v，預期 2 筆（submitted + cancelling）", batches)
	}
}

// 驗證 Codex #1：ActiveOrRetryableStageRunSnapshots 正確使用 items.until_stage、created_at DESC/rowid DESC、
// skipped 僅限 block_reason='cancelled' 且需存在 task 並無未完成 task、且排除軟刪影音。
func TestActiveOrRetryableStageRunSnapshotsCodex1(t *testing.T) {
	ctx := context.Background()
	st, dir, _ := openProvidersStore(t)

	snapJSON := `{"stages":{"correct":{"executor":"api","provider":"p1","model":"m1"},"translate":{"executor":"api","provider":"p2","model":"m2"}}}`
	var snapID, id1, id2 string
	err := st.Tx(ctx, func(r *store.Repo) error {
		var err error
		snapID, err = r.EnsureSnapshot(ctx, "sha-snap-1", snapJSON)
		if err != nil {
			return err
		}
		it1, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: "it111111111", URL: "https://example.com/1",
			UntilStage: "correct",
		})
		if err != nil {
			return err
		}
		id1 = it1.ID
		it2, _, err := r.InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: "it222222222", URL: "https://example.com/2",
			UntilStage: "publish",
		})
		if err != nil {
			return err
		}
		id2 = it2.ID
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	rawDB, err := sqlitedb.Open(filepath.Join(dir, store.DBFileName), false)
	if err != nil {
		t.Fatal(err)
	}
	defer rawDB.Close()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := rawDB.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("exec %s: %v", q, err)
		}
	}

	// it-1: pending runs（correct 在 until_stage 內，translate 在 until_stage 之後）
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,config_snapshot_id,created_at) VALUES('sr-1-cor',?,'correct','pending',?,1000)`, id1, snapID)
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,config_snapshot_id,created_at) VALUES('sr-1-trn',?,'translate','pending',?,1000)`, id1, snapID)

	// it-2:
	// (a) correct: 較舊 failed，較新 created_at done → 最新是 done，不應納入
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,config_snapshot_id,created_at) VALUES('sr-2-cor-old',?,'correct','failed',?,1000)`, id2, snapID)
	mustExec(`INSERT INTO tasks(id,stage_run_id,kind,executor,resource_class,state,priority,created_at) VALUES('tk-cor-old','sr-2-cor-old','chunk','api','llm','failed',0,1000)`)
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,config_snapshot_id,created_at) VALUES('sr-2-cor-new',?,'correct','done',?,2000)`, id2, snapID)

	// (b) translate: skipped + block_reason='cancelled' + finished task → 應納入（可 RetryTask）
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,block_reason,config_snapshot_id,created_at) VALUES('sr-2-trn',?,'translate','skipped','cancelled',?,2000)`, id2, snapID)
	mustExec(`INSERT INTO tasks(id,stage_run_id,kind,executor,resource_class,state,priority,created_at) VALUES('tk-trn','sr-2-trn','chunk','api','llm','cancelled',0,2000)`)

	// (c) proofread: skipped + block_reason='off' + finished task → 不得納入（非 cancelled）
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,block_reason,config_snapshot_id,created_at) VALUES('sr-2-prf',?,'proofread','skipped','off',?,2000)`, id2, snapID)
	mustExec(`INSERT INTO tasks(id,stage_run_id,kind,executor,resource_class,state,priority,created_at) VALUES('tk-prf','sr-2-prf','chunk','api','llm','cancelled',0,2000)`)

	// (d) note: failed 但無任何 task → 不得納入
	mustExec(`INSERT INTO stage_runs(id,item_id,stage,status,config_snapshot_id,created_at) VALUES('sr-2-note',?,'note','failed',?,2000)`, id2, snapID)

	rows, err := st.Read().ActiveOrRetryableStageRunSnapshots(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]store.ActiveStageRunSnapshot{}
	for _, r := range rows {
		got[r.ItemID+":"+r.Stage] = r
	}
	if _, ok := got[id1+":correct"]; !ok {
		t.Errorf("缺少 it-1:correct，得到 %+v", got)
	}
	if r, ok := got[id1+":translate"]; !ok || r.UntilStage != "correct" || r.HasActiveTask {
		t.Errorf("it-1:translate 應帶 UntilStage=correct 且 HasActiveTask=false，得到 %+v", r)
	}
	if _, ok := got[id2+":correct"]; ok {
		t.Errorf("it-2:correct 最新 run（依 created_at DESC）為 done，不應納入")
	}
	if _, ok := got[id2+":translate"]; !ok {
		t.Errorf("it-2:translate（skipped+cancelled+已完成 task）應納入")
	}
	if _, ok := got[id2+":proofread"]; ok {
		t.Errorf("it-2:proofread（skipped+block_reason=off）不應納入")
	}
	if _, ok := got[id2+":note"]; ok {
		t.Errorf("it-2:note（failed 但無 task）不應納入")
	}
}

// 專用升級測試：從 schema-39 含既有 provider_api_key 密文升級至 40，驗證 ResetSecrets 保留設定表，
// 且單調 revision 嚴格遞增。
func TestUpgradeSchema39To40AndResetSecrets(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC))
	dir := t.TempDir()

	// 只跑 00001..00039 建出 schema-39 資料庫
	migs39 := fstest.MapFS{}
	entries, err := fs.ReadDir(store.MigrationsFS(), ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() >= "00040_" {
			continue
		}
		b, err := fs.ReadFile(store.MigrationsFS(), e.Name())
		if err != nil {
			t.Fatal(err)
		}
		migs39[e.Name()] = &fstest.MapFile{Data: b}
	}

	st39, err := store.Open(ctx, dir, clk, store.Options{Migrations: migs39})
	if err != nil {
		t.Fatalf("open schema 39: %v", err)
	}
	if v, err := st39.SchemaVersion(ctx); err != nil || v != 39 {
		t.Fatalf("schema version = %d (%v), want 39", v, err)
	}
	// 寫入舊版 provider_api_key 密文
	masterKey := "0123456789abcdef0123456789abcdef"
	keys39, err := secrets.Open(ctx, st39, masterKey, secrets.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	svcs := secrets.NewServices(st39, keys39)
	legacyKey := "sk-legacy-key-9999"
	if _, err := svcs.Put(ctx, secrets.ServiceSettingsUpdate{
		Providers: map[string]secrets.ServiceProviderUpdate{"openai": {APIKey: &legacyKey}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st39.Close(); err != nil {
		t.Fatal(err)
	}

	// 升級到最新 schema (40)
	st40, err := store.Open(ctx, dir, clk)
	if err != nil {
		t.Fatalf("upgrade 39->40: %v", err)
	}
	defer st40.Close()
	if v, err := st40.SchemaVersion(ctx); err != nil || v != 40 {
		t.Fatalf("upgraded schema version = %d (%v), want 40", v, err)
	}

	// 既有 provider_api_key 仍可解密，新表為空（代表 enabled_models=[] / model_scoping=false）
	keys40, err := secrets.Open(ctx, st40, masterKey, secrets.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	svcs40 := secrets.NewServices(st40, keys40)
	gotKey, ok, err := svcs40.ReadProviderKeyIn(ctx, st40.Read(), "openai")
	if err != nil || !ok || gotKey != legacyKey {
		t.Fatalf("升級後既有 provider_api_key = %q ok=%v (%v)", gotKey, ok, err)
	}
	scopes, err := st40.Read().ListProviderModelScopes(ctx)
	if err != nil || len(scopes) != 0 {
		t.Fatalf("升級後既有 scopes = %+v (%v)，預期空", scopes, err)
	}

	// 寫入 DB provider、DB secret 與 scope，執行 ResetSecrets 應保留 api_providers 與 provider_model_scopes，僅清除密文
	sealed, err := svcs40.SealDBProviderKey("custom1", "sk-db-provider-12345")
	if err != nil {
		t.Fatal(err)
	}
	err = st40.Tx(ctx, func(r *store.Repo) error {
		rev, err := r.NextProviderRevisionTx(ctx)
		if err != nil {
			return err
		}
		if err := r.InsertAPIProvider(ctx, store.APIProvider{
			ID: "custom1", Kind: "llm", Type: "openai", BaseURL: "https://api.example.com/v1", Version: rev,
		}); err != nil {
			return err
		}
		if err := r.UpsertProviderModelScope(ctx, "database", "llm", "custom1", []store.ProviderModelEntry{{ID: "m1"}}, rev); err != nil {
			return err
		}
		return svcs40.PutDBProviderKeyTx(ctx, r, "custom1", sealed)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := secrets.ResetSecrets(ctx, st40, masterKey, true); err != nil {
		t.Fatalf("ResetSecrets: %v", err)
	}
	if _, err := st40.Read().GetAPIProvider(ctx, "custom1"); err != nil {
		t.Fatalf("ResetSecrets 後應保留 api_providers：%v", err)
	}
	if _, err := st40.Read().GetProviderModelScope(ctx, "database", "llm", "custom1"); err != nil {
		t.Fatalf("ResetSecrets 後應保留 provider_model_scopes：%v", err)
	}
	keysAfter, err := secrets.Open(ctx, st40, masterKey, secrets.TestKDF)
	if err != nil {
		t.Fatal(err)
	}
	svcsAfter := secrets.NewServices(st40, keysAfter)
	if k, ok, err := svcsAfter.ReadDBProviderKeyIn(ctx, st40.Read(), "custom1"); err != nil || ok || k != "" {
		t.Fatalf("ResetSecrets 後密文應已清除，得到 %q ok=%v (%v)", k, ok, err)
	}
	// 驗證單調 revision 永不歸零
	var rev1, rev2 int64
	if err := st40.Tx(ctx, func(r *store.Repo) error {
		var err error
		rev1, err = r.NextProviderRevisionTx(ctx)
		if err != nil {
			return err
		}
		rev2, err = r.NextProviderRevisionTx(ctx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if rev1 < 1 || rev2 <= rev1 {
		t.Fatalf("NextProviderRevisionTx 非嚴格遞增：%d -> %d", rev1, rev2)
	}
	if _, err := st40.Read().GetAPIProvider(ctx, "missing"); !errors.Is(err, store.ErrNotFound) && !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("missing provider err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, store.BackupsDirName, store.PreMigrationName(39))); err != nil {
		t.Errorf("缺少 schema-39 升級前快照：%v", err)
	}
}
