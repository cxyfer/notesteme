package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/validate"
)

// ChannelOverrides 是頻道層的覆寫（PRF-R8）。ChannelID 為空字串代表頻道還不存在（用 natural key 讀取時）。
type ChannelOverrides struct {
	ChannelID  string
	Platform   string
	ExternalID string
	Overrides  map[string]any
	UpdatedAt  time.Time
}

// overridablePlatforms 是可以用 natural key 建立頻道覆寫的平台（local 沒有頻道，D14）。
var overridablePlatforms = []string{source.PlatformYouTube, source.PlatformBilibili, source.PlatformPodcast}

// splitChannelKey 把 "<platform>:<external_id>" 拆開；UUID（沒有冒號）回傳 ok 為 false。
func splitChannelKey(key string) (platform, externalID string, ok bool) {
	platform, externalID, ok = strings.Cut(key, ":")
	return platform, externalID, ok
}

func channelOverridesOf(ch store.Channel) (ChannelOverrides, error) {
	ov, err := decodeOverrides(ch.Overrides)
	if err != nil {
		return ChannelOverrides{}, err
	}
	return ChannelOverrides{
		ChannelID: ch.ID, Platform: ch.Platform, ExternalID: ch.ExternalID, Overrides: orEmpty(ov), UpdatedAt: ch.UpdatedAt,
	}, nil
}

// ChannelOverrides 讀取頻道覆寫。key 是頻道的 UUID，或 "<platform>:<external_id>"（D14）。
// UUID 找不到回傳 store.ErrNotFound；natural key 找不到時不是錯誤（ChannelID 為空、Overrides 為空物件）。
func (p *Pipeline) ChannelOverrides(ctx context.Context, key string) (ChannelOverrides, error) {
	r := p.st.Read()
	platform, externalID, natural := splitChannelKey(key)
	if !natural {
		ch, err := r.ChannelByID(ctx, key)
		if err != nil {
			return ChannelOverrides{}, err
		}
		return channelOverridesOf(ch)
	}
	if err := checkChannelKey(platform, externalID); err != nil {
		return ChannelOverrides{}, err
	}
	ch, err := r.ChannelByKey(ctx, platform, externalID)
	if errors.Is(err, store.ErrNotFound) {
		return ChannelOverrides{Platform: platform, ExternalID: externalID, Overrides: map[string]any{}}, nil
	}
	if err != nil {
		return ChannelOverrides{}, err
	}
	return channelOverridesOf(ch)
}

// PatchChannelOverrides 以 RFC 7396 merge patch 修改頻道覆寫（驗證種類是 KindOverride）。
// natural key 找不到頻道時建立它（title 留空）；platform 只能是 youtube、bilibili、podcast（D14）。
func (p *Pipeline) PatchChannelOverrides(ctx context.Context, key string, patch map[string]any) (ChannelOverrides, error) {
	platform, externalID, natural := splitChannelKey(key)
	if natural {
		if err := checkChannelKey(platform, externalID); err != nil {
			return ChannelOverrides{}, err
		}
	}
	var out ChannelOverrides
	err := p.st.Tx(ctx, func(r *store.Repo) error {
		var ch store.Channel
		var err error
		if natural {
			ch, err = r.ChannelByKey(ctx, platform, externalID)
			if errors.Is(err, store.ErrNotFound) {
				var id string
				if id, err = r.UpsertChannel(ctx, store.Channel{Platform: platform, ExternalID: externalID}); err == nil {
					ch, err = r.ChannelByID(ctx, id)
				}
			}
		} else {
			ch, err = r.ChannelByID(ctx, key)
		}
		if err != nil {
			return err
		}
		base, err := decodeOverrides(ch.Overrides)
		if err != nil {
			return err
		}
		merged := MergePatch(base, patch)
		deps, err := p.txValidateDeps(ctx, r)
		if err != nil {
			return err
		}
		if fs := ValidateLayer(ctx, merged, KindOverride, deps); len(fs) > 0 {
			return invalidFields(fs)
		}
		global, err := globalConfigIn(ctx, r)
		if err != nil {
			return err
		}
		// 依 PRF-R2 / D5，頻道覆寫會套在處理方案（Profile）之上；不可跳過 Profile 層直接僅用 Global + Channel
		// 驗證（否則繼承 Profile engine: gemini 或 pipeline 而省略 engine 的合法頻道覆寫會遭誤殺）。
		// 先檢查 fallback 來源有效性，再檢查是否存在至少一個既有處理方案（或無方案時以 Global）能合法合成。
		effGlobal, err := BuildEffective(global, merged)
		if err != nil {
			return err
		}
		if ffs := validateFallbackSources(effGlobal, deps); len(ffs) > 0 {
			return invalidFields(ffs)
		}
		configs, err := r.CurrentProfileConfigs(ctx)
		if err != nil {
			return err
		}
		if len(configs) == 0 {
			if cfs := ValidateComposedEffective(effGlobal, deps); len(cfs) > 0 {
				return invalidFields(cfs)
			}
		} else {
			var firstErr []validate.FieldError
			anyOK := false
			for _, rawProf := range configs {
				profMap, perr := decodeOverrides(json.RawMessage(rawProf))
				if perr != nil {
					return perr
				}
				eff, berr := BuildEffective(global, profMap, merged)
				if berr != nil {
					continue
				}
				cfs := ValidateComposedEffective(eff, deps)
				if len(cfs) == 0 {
					anyOK = true
					break
				}
				if firstErr == nil {
					firstErr = cfs
				}
			}
			if !anyOK && len(firstErr) > 0 {
				return invalidFields(firstErr)
			}
		}
		raw, err := json.Marshal(merged)
		if err != nil {
			return err
		}
		if err := r.SetChannelOverrides(ctx, ch.ID, string(raw)); err != nil {
			return err
		}
		ch, err = r.ChannelByID(ctx, ch.ID)
		if err != nil {
			return err
		}
		out, err = channelOverridesOf(ch)
		return err
	})
	if err != nil {
		return ChannelOverrides{}, err
	}
	return out, nil
}

// checkChannelKey 檢查 natural key 的 platform 與 external_id；讀取與修改用同一套規則（D14）。
func checkChannelKey(platform, externalID string) error {
	if !slices.Contains(overridablePlatforms, platform) {
		return invalidFields([]validate.FieldError{{Path: "id", Message: "platform 只能是 youtube、bilibili 或 podcast。"}})
	}
	if externalID == "" {
		return invalidFields([]validate.FieldError{{Path: "id", Message: "缺少頻道的 external_id。"}})
	}
	return nil
}
