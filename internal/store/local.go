package store

import (
	"context"

	"github.com/cxyfer/notesteme/internal/store/sqlcdb"
)

// 這些方法都掛在 Repo 上，所以在 Store.Tx 的 callback 中用傳進來的 Repo 呼叫，就和
// ItemByKey、InsertItemIfAbsent、DeleteTombstones 同在一個交易裡（IngestLocal 的用法見 IngestLocal 的說明）。

// ItemByLocalSHA 以內容 sha256 查詢本機影音（含垃圾桶中的）：只找 platform 為 local 且 content_sha256 非空的影音。
// 有多筆時回傳最早新增的；找不到（或 sha 為空）回傳 ErrNotFound。
func (r *Repo) ItemByLocalSHA(ctx context.Context, sha string) (Item, error) {
	if sha == "" {
		return Item{}, ErrNotFound
	}
	row, err := r.q.ItemByLocalSHA(ctx, sha)
	if err != nil {
		return Item{}, notFound(err)
	}
	return itemFromRow(row), nil
}

// dbtx 回傳目前 Repo 綁定的連線（交易、寫入或唯讀），用於未經 sqlc 的補充查詢。
func (r *Repo) dbtx() sqlcdb.DBTX {
	if r.tx != nil {
		return r.tx
	}
	if r.q == r.s.wq {
		return r.s.w
	}
	return r.s.r
}

// ItemByPlatformSHA 以平台與內容 sha256 查詢影音（local 或 subtitle，含垃圾桶中的）；找不到或 sha 為空回傳 ErrNotFound。
func (r *Repo) ItemByPlatformSHA(ctx context.Context, platform, sha string) (Item, error) {
	if sha == "" {
		return Item{}, ErrNotFound
	}
	if platform == "local" {
		return r.ItemByLocalSHA(ctx, sha)
	}
	const q = `SELECT id, platform, external_id, part, channel_id, profile_id, overrides_json, until_stage, title, url, published_at, duration_s, original_lang, lang_source, lang_mixed, availability, media_kind, metadata_json, created_at, deleted_at, title_fold, source_path, content_sha256, origin, profile_version, subscription_id, read_state FROM items
WHERE platform = ?1 AND content_sha256 <> '' AND content_sha256 = ?2
ORDER BY (deleted_at IS NOT NULL), created_at, rowid
LIMIT 1`
	var i sqlcdb.Item
	err := r.dbtx().QueryRowContext(ctx, q, platform, sha).Scan(
		&i.ID, &i.Platform, &i.ExternalID, &i.Part, &i.ChannelID, &i.ProfileID, &i.OverridesJson,
		&i.UntilStage, &i.Title, &i.Url, &i.PublishedAt, &i.DurationS, &i.OriginalLang, &i.LangSource,
		&i.LangMixed, &i.Availability, &i.MediaKind, &i.MetadataJson, &i.CreatedAt, &i.DeletedAt,
		&i.TitleFold, &i.SourcePath, &i.ContentSha256, &i.Origin, &i.ProfileVersion, &i.SubscriptionID, &i.ReadState,
	)
	if err != nil {
		return Item{}, notFound(err)
	}
	return itemFromRow(i), nil
}

// LocalTombstoneBlocks 回報永久刪除的紀錄是否擋住這個本機檔案重新加入：
// tombstone 的 sha256 與 sha 相同，或同一個 external_id（part 0）的 tombstone sha256 為空
// （當時還沒算出雜湊就被刪除）。sha 為空時只比對後者。
func (r *Repo) LocalTombstoneBlocks(ctx context.Context, externalID, sha string) (bool, error) {
	return r.q.LocalTombstoneBlocks(ctx, sqlcdb.LocalTombstoneBlocksParams{Sha: sha, ExternalID: externalID})
}

// PlatformTombstoneBlocks 依平台檢查永久刪除 tombstone 是否擋住這個檔案重新加入（支援 local 與 subtitle）。
func (r *Repo) PlatformTombstoneBlocks(ctx context.Context, platform, externalID, sha string) (bool, error) {
	if platform == "local" {
		return r.LocalTombstoneBlocks(ctx, externalID, sha)
	}
	const q = `SELECT EXISTS (
  SELECT 1 FROM item_tombstones
  WHERE platform = ?1
    AND ((sha256 <> '' AND sha256 = ?2)
         OR (external_id = ?3 AND part = 0 AND sha256 = ''))
) AS blocked`
	var blocked bool
	err := r.dbtx().QueryRowContext(ctx, q, platform, sha, externalID).Scan(&blocked)
	return blocked, err
}

// DeleteLocalTombstonesBySHA 移除內容雜湊為 sha 的本機 tombstone，回傳移除的筆數；sha 為空時什麼都不做。
// 上傳相同內容的檔案時，與依鍵移除（DeleteTombstones）在同一個交易中呼叫。
func (r *Repo) DeleteLocalTombstonesBySHA(ctx context.Context, sha string) (int64, error) {
	if sha == "" {
		return 0, nil
	}
	return r.q.DeleteLocalTombstonesBySHA(ctx, sha)
}

// DeletePlatformTombstonesBySHA 移除指定平台且內容雜湊為 sha 的 tombstone。
func (r *Repo) DeletePlatformTombstonesBySHA(ctx context.Context, platform, sha string) (int64, error) {
	if sha == "" {
		return 0, nil
	}
	if platform == "local" {
		return r.DeleteLocalTombstonesBySHA(ctx, sha)
	}
	res, err := r.dbtx().ExecContext(ctx, `DELETE FROM item_tombstones WHERE platform = ?1 AND sha256 <> '' AND sha256 = ?2`, platform, sha)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// HasOutputPath 回報指定絕對路徑是否已是 Notesteme 寫出的輸出檔，供 inbox 避免重複入庫自家輸出的 sidecar 字幕。
func (r *Repo) HasOutputPath(ctx context.Context, path string) (bool, error) {
	if path == "" {
		return false, nil
	}
	var exists bool
	err := r.dbtx().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM outputs WHERE path = ?1)`, path).Scan(&exists)
	return exists, err
}

// UploadFile 是一個上傳影音的原始檔位置，備份用。
type UploadFile struct {
	ItemID string
	// SourcePath 是相對資料目錄的 uploads/<id>/<name>。
	SourcePath string
	// SHA256 是內容雜湊；舊資料可能為空。
	SHA256 string
}

// UploadFiles 列出所有上傳（origin upload）與純字幕項目補掛上傳媒體的檔案位置（含垃圾桶中的），依新增順序。
func (r *Repo) UploadFiles(ctx context.Context) ([]UploadFile, error) {
	return queryUploadFiles(ctx, r.dbtx())
}

func queryUploadFiles(ctx context.Context, db sqlcdb.DBTX) ([]UploadFile, error) {
	rows, err := db.QueryContext(ctx, `
SELECT id, source_path, content_sha256, rowid AS sort_ord
FROM items
WHERE origin = 'upload'
UNION ALL
SELECT id,
       CAST(json_extract(metadata_json, '$.attached_media.path') AS TEXT) AS source_path,
       COALESCE(CAST(json_extract(metadata_json, '$.attached_media.sha256') AS TEXT), '') AS content_sha256,
       rowid AS sort_ord
FROM items
WHERE platform = 'subtitle'
  AND CAST(json_extract(metadata_json, '$.attached_media.kind') AS TEXT) = 'upload'
  AND COALESCE(CAST(json_extract(metadata_json, '$.attached_media.path') AS TEXT), '') <> ''
ORDER BY sort_ord, source_path
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UploadFile
	for rows.Next() {
		var f UploadFile
		var sortOrd int64
		if err := rows.Scan(&f.ItemID, &f.SourcePath, &f.SHA256, &sortOrd); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SetItemContentSHA 寫入影音的內容雜湊；已經有雜湊時不覆蓋（只在 content_sha256 為空時寫入）。
func (r *Repo) SetItemContentSHA(ctx context.Context, id, sha string) error {
	return r.q.SetItemContentSHA(ctx, sqlcdb.SetItemContentSHAParams{Sha: sha, ID: id})
}
