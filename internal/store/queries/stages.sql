-- name: GetSnapshotIDBySHA :one
SELECT id FROM config_snapshots WHERE sha256 = sqlc.arg(sha256);

-- name: InsertSnapshot :exec
INSERT INTO config_snapshots (id, sha256, config_json, created_at)
VALUES (sqlc.arg(id), sqlc.arg(sha256), sqlc.arg(config_json), sqlc.arg(created_at));

-- name: InsertSnapshotWithLayers :exec
INSERT INTO config_snapshots (id, sha256, config_json, layers_json, created_at)
VALUES (sqlc.arg(id), sqlc.arg(sha256), sqlc.arg(config_json), sqlc.arg(layers_json), sqlc.arg(created_at));

-- name: SnapshotLayers :one
SELECT layers_json FROM config_snapshots WHERE id = sqlc.arg(id);

-- name: RebindPendingRuns :many
-- Re-bind the stage runs of one item that have not started (pending, never started, not metadata) from one snapshot to another.
UPDATE stage_runs SET config_snapshot_id = sqlc.arg(to_id)
WHERE item_id = sqlc.arg(item_id) AND config_snapshot_id = sqlc.arg(from_id)
  AND stage <> 'metadata' AND status = 'pending' AND started_at IS NULL
RETURNING id;

-- name: SnapshotConfig :one
SELECT config_json FROM config_snapshots WHERE id = sqlc.arg(id);

-- name: InsertStageRun :exec
INSERT INTO stage_runs (id, item_id, stage, lang, variant, status, config_snapshot_id, created_at)
VALUES (sqlc.arg(id), sqlc.arg(item_id), sqlc.arg(stage), sqlc.arg(lang), sqlc.arg(variant), sqlc.arg(status),
        sqlc.arg(config_snapshot_id), sqlc.arg(created_at));

-- name: StageRunByID :one
SELECT * FROM stage_runs WHERE id = sqlc.arg(id);

-- name: StageRunsByItem :many
SELECT * FROM stage_runs WHERE item_id = sqlc.arg(item_id) ORDER BY created_at, rowid;

-- name: SetStageState :one
-- Every descriptive column is written (unset means cleared); started_at only changes when given,
-- finished_at is always overwritten. resume_on is only kept while the new status is blocked.
-- log_excerpt is written as given (NULL clears it; only failed and blocked carry one, PIPE-R16).
UPDATE stage_runs SET
  status        = sqlc.arg(status),
  block_reason  = sqlc.arg(block_reason),
  resume_on     = CASE WHEN sqlc.arg(status) = 'blocked' THEN CAST(sqlc.arg(resume_on) AS TEXT) ELSE '' END,
  error_class   = sqlc.arg(error_class),
  error_message = sqlc.arg(error_message),
  actions_json  = sqlc.arg(actions_json),
  not_before    = sqlc.narg(not_before),
  started_at    = COALESCE(sqlc.narg(started_at), started_at),
  finished_at   = sqlc.narg(finished_at),
  log_excerpt   = sqlc.narg(log_excerpt)
WHERE id = sqlc.arg(id)
RETURNING item_id, stage, status;

-- name: SetStageNote :one
-- Only the descriptive message and actions change; status, timestamps, results and the resume
-- condition stay as they are (used to flag a finished stage whose input changed later).
UPDATE stage_runs SET
  error_message = sqlc.arg(error_message),
  actions_json  = sqlc.arg(actions_json)
WHERE id = sqlc.arg(id)
RETURNING item_id, stage, status;

-- name: SetStageResult :exec
UPDATE stage_runs SET
  executor       = sqlc.arg(executor),
  cache_key      = sqlc.arg(cache_key),
  impl_version   = sqlc.arg(impl_version),
  artifact_id    = NULLIF(CAST(sqlc.arg(artifact_id) AS TEXT), '')
WHERE id = sqlc.arg(id);

-- name: DoneStageByCacheKey :one
-- A run whose artifact is marked corrupt is not a cache hit (NFR-REL-2): rerunning the step must produce it again.
SELECT * FROM stage_runs
WHERE stage_runs.item_id = sqlc.arg(item_id) AND stage_runs.stage = sqlc.arg(stage)
  AND stage_runs.cache_key = sqlc.arg(cache_key) AND stage_runs.status = 'done'
  AND NOT EXISTS (SELECT 1 FROM artifacts AS c WHERE c.id = stage_runs.artifact_id AND c.corrupt_at IS NOT NULL)
ORDER BY stage_runs.created_at DESC, stage_runs.rowid DESC LIMIT 1;

-- name: MarkStageRunning :one
-- Claiming a task marks its stage as running and clears the previous message and finish time.
UPDATE stage_runs SET status = 'running', block_reason = '', resume_on = '', error_class = '', error_message = '',
  actions_json = '[]', not_before = NULL, started_at = CAST(sqlc.arg(started_at) AS INTEGER), finished_at = NULL
WHERE id = sqlc.arg(id)
RETURNING item_id, stage, status;

-- name: ResetRunningStage :one
-- When a lease goes back to the queue, a stage still running returns to pending (no row when it was not running).
-- started_at is cleared: a run that was only claimed never really executed, so it must not be listed as executed.
UPDATE stage_runs SET status = 'pending', started_at = NULL WHERE id = sqlc.arg(id) AND status = 'running'
RETURNING item_id, stage, status;

-- name: ExecutedRunsByItem :many
-- Runs that were actually started, newest first, with the effective config they used.
SELECT sr.id, sr.stage, sr.status, sr.started_at, sr.finished_at, sr.cache_key, sr.impl_version, cs.config_json
FROM stage_runs sr
JOIN config_snapshots cs ON cs.id = sr.config_snapshot_id
WHERE sr.item_id = sqlc.arg(item_id) AND sr.started_at IS NOT NULL
ORDER BY sr.started_at DESC, sr.rowid DESC;

-- name: BlockedRunsByResume :many
-- Stage runs of live items that are the latest run of their (item, stage), blocked, and waiting for the given resume token.
SELECT sr.* FROM stage_runs sr
JOIN items i ON i.id = sr.item_id
WHERE i.deleted_at IS NULL AND sr.status = 'blocked' AND sr.resume_on = sqlc.arg(resume_on)
  AND sr.rowid = (
    SELECT s2.rowid FROM stage_runs s2 WHERE s2.item_id = sr.item_id AND s2.stage = sr.stage
    ORDER BY s2.created_at DESC, s2.rowid DESC LIMIT 1)
ORDER BY sr.created_at, sr.rowid;

-- name: ActiveOrRetryableStageRunSnapshots :many
-- Active, pending, or retryable latest stage runs of live items with their config snapshots.
-- Callers filter pending runs without active tasks beyond items.until_stage and inspect only sr.stage.
SELECT sr.id AS stage_run_id, sr.item_id, sr.stage, sr.status, it.until_stage, it.platform, it.external_id, it.part,
       cs.config_json,
       CAST(EXISTS (
         SELECT 1 FROM tasks AS ta
         WHERE ta.stage_run_id = sr.id AND ta.state IN ('pending', 'leased', 'waiting')
       ) AS INTEGER) AS has_active_task
FROM stage_runs AS sr
JOIN config_snapshots AS cs ON cs.id = sr.config_snapshot_id
JOIN items AS it ON it.id = sr.item_id
WHERE it.deleted_at IS NULL
  AND (
    sr.status IN ('running', 'waiting', 'awaiting_agent', 'blocked')
    OR EXISTS (
      SELECT 1 FROM tasks AS t
      WHERE t.stage_run_id = sr.id AND t.state IN ('pending', 'leased', 'waiting')
    )
    OR sr.status = 'pending'
    OR (
      (sr.status = 'failed' OR (sr.status = 'skipped' AND sr.block_reason = 'cancelled'))
      AND sr.id = (
        SELECT sr2.id FROM stage_runs AS sr2
        WHERE sr2.item_id = sr.item_id AND sr2.stage = sr.stage
        ORDER BY sr2.created_at DESC, sr2.rowid DESC LIMIT 1
      )
      AND EXISTS (
        SELECT 1 FROM tasks AS t1
        WHERE t1.stage_run_id = sr.id
      )
      AND NOT EXISTS (
        SELECT 1 FROM tasks AS t2
        WHERE t2.stage_run_id = sr.id AND t2.state IN ('pending', 'leased', 'waiting')
      )
    )
  )
ORDER BY sr.id;
