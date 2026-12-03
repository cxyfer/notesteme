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
    '{"outputs":[{"formats":["srt"],"target":"sidecar"}],"stages":{"chapters":{"executor":"off"},"frames":{"executor":"off"},"note":{"executor":"off"},"proofread":{"reflect":true},"sponsorblock":{"enabled":false}}}',
    'cf4df5a68324d7acb13ae9449cf59917656fa45935c5a96688ad0e1e88ced190',
    0
)
ON CONFLICT (name, version) DO NOTHING;

-- +goose Down
DELETE FROM profile_versions WHERE name = 'subtitle';
DELETE FROM profiles WHERE name = 'subtitle' AND builtin = 1;
