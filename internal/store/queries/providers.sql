-- DB-managed API providers and source-qualified model scopes (migration 00040).

-- name: ListAPIProviders :many
SELECT * FROM api_providers ORDER BY id;

-- name: GetAPIProvider :one
SELECT * FROM api_providers WHERE id = sqlc.arg(id);

-- name: InsertAPIProvider :exec
INSERT INTO api_providers (id, kind, type, base_url, rpm, tpm, default_model, version, created_at, updated_at)
VALUES (sqlc.arg(id), sqlc.arg(kind), sqlc.arg(type), sqlc.arg(base_url), sqlc.arg(rpm), sqlc.arg(tpm),
        sqlc.arg(default_model), sqlc.arg(version), sqlc.arg(created_at), sqlc.arg(updated_at));

-- name: UpdateAPIProvider :execrows
UPDATE api_providers SET
  type          = sqlc.arg(type),
  base_url      = sqlc.arg(base_url),
  rpm           = sqlc.arg(rpm),
  tpm           = sqlc.arg(tpm),
  default_model = sqlc.arg(default_model),
  version       = sqlc.arg(version),
  updated_at    = sqlc.arg(updated_at)
WHERE id = sqlc.arg(id);

-- name: DeleteAPIProvider :execrows
DELETE FROM api_providers WHERE id = sqlc.arg(id);

-- name: ListProviderModelScopes :many
SELECT * FROM provider_model_scopes ORDER BY source, kind, provider_id;

-- name: GetProviderModelScope :one
SELECT * FROM provider_model_scopes
WHERE source = sqlc.arg(source) AND kind = sqlc.arg(kind) AND provider_id = sqlc.arg(provider_id);

-- name: UpsertProviderModelScope :exec
INSERT INTO provider_model_scopes (source, kind, provider_id, enabled_models_json, version, updated_at)
VALUES (sqlc.arg(source), sqlc.arg(kind), sqlc.arg(provider_id), sqlc.narg(enabled_models_json),
        sqlc.arg(version), sqlc.arg(updated_at))
ON CONFLICT (source, kind, provider_id) DO UPDATE SET
  enabled_models_json = excluded.enabled_models_json,
  version             = excluded.version,
  updated_at          = excluded.updated_at;

-- name: DeleteProviderModelScope :execrows
DELETE FROM provider_model_scopes
WHERE source = sqlc.arg(source) AND kind = sqlc.arg(kind) AND provider_id = sqlc.arg(provider_id);
