-- +goose Up
-- Built-in subtitle translation & proofreading profile.
-- Turns off video-specific stages (sponsorblock, chapters, frames, note), enables reflective
-- proofreading config, and outputs sidecar SRT files while inheriting global LLM providers.
INSERT INTO profiles (name, current_version, builtin, created_at, updated_at)
VALUES ('subtitle', 1, 1, 0, 0)
ON CONFLICT (name) DO NOTHING;

INSERT INTO profile_versions (name, version, config_json, sha256, created_at)
VALUES (
    'subtitle',
    1,
    '{"outputs":[{"formats":["srt"],"target":"sidecar"}],"stages":{"chapters":{"executor":"off"},"frames":{"executor":"off"},"note":{"executor":"off"},"proofread":{"executor":"api","reflect":true},"sponsorblock":{"enabled":false}}}',
    'b37724038bb6772ab034b7bec721c2e9f8a01b20297501ce9d90b644b860e22b',
    0
)
ON CONFLICT (name, version) DO NOTHING;

-- +goose Down
DELETE FROM profile_versions WHERE name = 'subtitle';
DELETE FROM profiles WHERE name = 'subtitle' AND builtin = 1;
