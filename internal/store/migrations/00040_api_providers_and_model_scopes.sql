-- +goose Up
-- DB 管理的 API provider（ADR-0013，不含 command 類型）與 source-qualified 模型範圍設定。
-- 所有時間欄位為 Unix 毫秒，取自注入的 clock；version 取自單調遞增計數器 settings['providers.revision']。

CREATE TABLE api_providers (
    id            TEXT    PRIMARY KEY,
    kind          TEXT    NOT NULL CHECK (kind IN ('llm', 'asr')),
    type          TEXT    NOT NULL,
    base_url      TEXT    NOT NULL DEFAULT '',
    rpm           INTEGER NOT NULL DEFAULT 0 CHECK (rpm >= 0),
    tpm           INTEGER NOT NULL DEFAULT 0 CHECK (tpm >= 0),
    default_model TEXT    NOT NULL DEFAULT '',
    version       INTEGER NOT NULL CHECK (version >= 1),
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    CHECK (
        (kind = 'llm' AND type IN ('anthropic', 'openai', 'gemini')) OR
        (kind = 'asr' AND type IN ('openai-compatible', 'mistral'))
    ),
    CHECK (kind = 'asr' OR default_model = ''),
    CHECK (kind = 'llm' OR (rpm = 0 AND tpm = 0))
) STRICT;

-- provider_model_scopes 按 (source, kind, provider_id) 隔離各來源的模型範圍。
-- 無列（僅限未設定過之 builtin/config_file）或 enabled_models_json IS NULL 代表未限制；
-- 清空時更新為 NULL 並遞增 version；新建 database provider 一律寫入帶新 version 的列。
CREATE TABLE provider_model_scopes (
    source              TEXT    NOT NULL CHECK (source IN ('builtin', 'config_file', 'database')),
    kind                TEXT    NOT NULL CHECK (kind IN ('llm', 'asr')),
    provider_id         TEXT    NOT NULL,
    enabled_models_json TEXT
        CHECK (enabled_models_json IS NULL OR (
            json_valid(enabled_models_json)
            AND json_type(enabled_models_json) = 'array'
            AND json_array_length(enabled_models_json) > 0
        )),
    version             INTEGER NOT NULL CHECK (version >= 1),
    updated_at          INTEGER NOT NULL,
    PRIMARY KEY (source, kind, provider_id)
) STRICT;

-- +goose Down
-- 憑證與重升政策：回滾僅移除結構表，不主動刪除 secrets 表中 kind = 'db_provider_api_key' 的密文，
-- 以保留非破壞性回滾空間且不碰觸 provider_api_key。重升後再次透過 POST /api/providers 建立同名 ID 時，
-- 若未提供 api_key 將於同一交易主動刪除任何殘留之 db_provider_api_key 密文，嚴禁新定義靜默繼承殘留憑證。
DROP TABLE provider_model_scopes;
DROP TABLE api_providers;
