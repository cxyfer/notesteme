package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cxyfer/notesteme/internal/bundle"
	"github.com/cxyfer/notesteme/internal/bundleops"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
)

// 這個檔案是 bundle 的匯出（BND-R1、R2）：組裝現行版本的字幕、筆記、章節、贊助片段與 frames，
// 安全清理、洩漏檢查與檔名規則由 internal/bundleops 負責。

// instanceIDKey 是 settings 中實例 ID 的鍵（BND-R1 的 created_by.instance_id）。
const instanceIDKey = "instance_id"

// ErrBundleLeak 表示組好的 bundle 含有本機路徑或 secret（BND-R2 的最後一道檢查）；這是程式錯誤，回 500。
var ErrBundleLeak = bundleops.ErrBundleLeak

// BundleExport 是匯出的結果：已經驗證（損毀、名稱、洩漏），Stream 寫出 zip。
type BundleExport = bundleops.Export

// InstanceID 回傳這個實例的 ID（UUIDv7）；第一次呼叫時產生並存進 settings。
func (p *Pipeline) InstanceID(ctx context.Context) (string, error) {
	if v, ok, err := p.st.Read().Setting(ctx, instanceIDKey); err != nil || ok {
		return v, err
	}
	var id string
	err := p.st.Tx(ctx, func(r *store.Repo) error {
		v, ok, err := r.Setting(ctx, instanceIDKey)
		if err != nil {
			return err
		}
		if ok {
			id = v
			return nil
		}
		id = store.NewID()
		return r.SetSetting(ctx, instanceIDKey, id)
	})
	return id, err
}

// SetInstanceID 設定實例 ID。只給驗收測試的 harness 使用（`the bundle instance ID is`）；必須是 UUID。
func (p *Pipeline) SetInstanceID(ctx context.Context, id string) error {
	if !bundleops.UUIDPattern.MatchString(id) {
		return invalidf("instance_id 必須是 UUID。")
	}
	return p.st.Tx(ctx, func(r *store.Repo) error { return r.SetSetting(ctx, instanceIDKey, strings.ToLower(id)) })
}

// BundleFileName 是代號轉成的檔名（BND-R1）：英數字、-、_ 之外的字元換成 -，最多 80 字元，加上 .notesteme.zip。
func BundleFileName(ref string) string { return bundleops.FileName(ref) }

// itemForBundle 以 ID 或代號找影音；垃圾桶中的回 *InTrashError（BND-R1：404 in_trash）。
func (p *Pipeline) itemForBundle(ctx context.Context, idOrRef string) (store.Item, error) {
	if _, _, _, ok := source.SplitRef(idOrRef); ok {
		return p.ResolveItem(ctx, idOrRef)
	}
	it, err := p.st.Read().ItemByID(ctx, idOrRef)
	if err != nil {
		return store.Item{}, err
	}
	if it.DeletedAt != nil {
		return store.Item{}, &InTrashError{ItemID: it.ID}
	}
	return it, nil
}

// ExportBundle 匯出影音的 bundle（BND-R1、R2）。錯誤：store.ErrNotFound、*InTrashError、ErrBundleLeak、產出檔損毀。
func (p *Pipeline) ExportBundle(ctx context.Context, idOrRef string) (BundleExport, error) {
	it, err := p.itemForBundle(ctx, idOrRef)
	if err != nil {
		return BundleExport{}, err
	}
	instance, err := p.InstanceID(ctx)
	if err != nil {
		return BundleExport{}, err
	}
	r := p.st.Read()
	arts, err := r.CurrentArtifacts(ctx, it.ID, "")
	if err != nil {
		return BundleExport{}, err
	}
	man := bundle.OutManifest{BundleVersion: 0, CreatedBy: bundle.OutCreatedBy{InstanceID: instance, AppVersion: p.appVersion()},
		CreatedAt: p.clock.Now().UTC().Format(time.RFC3339)}
	if man.Item, err = p.bundleItem(ctx, r, it); err != nil {
		return BundleExport{}, err
	}
	exported := map[string]bool{}
	for _, a := range arts {
		if slices.Contains(bundle.Kinds, a.Kind) {
			exported[a.ID] = true
		}
	}
	var entries []bundle.OutEntry
	for _, a := range arts {
		if !exported[a.ID] {
			continue
		}
		oa := bundle.OutArtifact{ID: a.ID, Kind: a.Kind, Format: a.Format, Path: bundle.ArtifactsDir + a.ID + ".json",
			Provenance: bundleops.SanitizeProvenance(a.Provenance)}
		if a.Lang != "" {
			lang := a.Lang
			oa.Lang = &lang
		}
		for _, par := range a.Parents {
			if exported[par] {
				oa.Parents = append(oa.Parents, par)
			}
		}
		if a.Kind == "transcript" {
			oa.Variant = a.Variant
		}
		entry := bundle.OutEntry{Path: oa.Path}
		switch a.Kind {
		case KindNote, KindFrames:
			// 內容要轉換，讀進記憶體（筆記的本文、畫面的清單都不大；畫面的圖片本身以檔案複製）。
			data, err := p.readArtifactBytes(a)
			if err != nil {
				return BundleExport{}, err
			}
			if a.Kind == KindFrames {
				body, imgs, err := p.exportFrames(it.ID, a, data)
				if err != nil {
					return BundleExport{}, err
				}
				data = body
				entries = append(entries, imgs...)
			} else {
				var doc noteDoc
				if err := json.Unmarshal(data, &doc); err != nil {
					return BundleExport{}, fmt.Errorf("讀取筆記 %s：%w", a.ID, err)
				}
				data = []byte(doc.Markdown)
				oa.Format, oa.Path = bundleops.FormatNote, bundle.ArtifactsDir+a.ID+".md"
			}
			entry = bundle.OutEntry{Path: oa.Path, Data: data}
		default:
			// 字幕、章節、贊助片段原樣放進 bundle：先以串流驗證 sha256（損毀時與整份讀取相同的錯誤），寫出時再從檔案複製。
			path := filepath.Join(p.dataDir, filepath.FromSlash(a.Path))
			size, sum, err := bundleops.FileSum(path)
			if err != nil {
				return BundleExport{}, err
			}
			if sum != a.SHA256 {
				return BundleExport{}, fmt.Errorf("%s：%w", a.Path, ErrCorruptArtifact)
			}
			entry.File, entry.SHA256, entry.Size = path, sum, size
		}
		entries = append(entries, entry)
		man.Artifacts = append(man.Artifacts, oa)
	}
	plan, err := bundle.Prepare(man, entries)
	if err != nil {
		return BundleExport{}, err
	}
	if err := bundleops.CheckLeak(ctx, p.log, p.leakConfig(), man, entries); err != nil {
		return BundleExport{}, err
	}
	return bundleops.NewExport(BundleFileName(source.Ref(it.Platform, it.ExternalID, it.Part)), it, plan), nil
}

func (p *Pipeline) appVersion() string {
	if p.version == "" {
		return "dev"
	}
	return p.version
}

// readArtifactBytes 讀取產出檔並確認 sha256。
func (p *Pipeline) readArtifactBytes(a store.Artifact) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(p.dataDir, filepath.FromSlash(a.Path)))
	if err != nil {
		return nil, err
	}
	if sha256Hex(b) != a.SHA256 {
		return nil, fmt.Errorf("%s：%w", a.Path, ErrCorruptArtifact)
	}
	return b, nil
}

// bundleItem 組出 manifest 的 item（BND-R2：local 影音的 external_id 是內容的 sha256，source_name 是不含目錄的檔名）。
func (p *Pipeline) bundleItem(ctx context.Context, r *store.Repo, it store.Item) (bundle.OutItem, error) {
	oi := bundle.OutItem{Platform: it.Platform, ExternalID: it.ExternalID, Title: bundleops.TruncateRunes(it.Title, 500),
		Availability: it.Availability}
	if !slices.Contains(bundle.Platforms, it.Platform) {
		return oi, fmt.Errorf("影音 %s 的平台 %q 不能匯出成 bundle", it.ID, it.Platform)
	}
	if it.Part > 0 {
		part := it.Part
		oi.Part = &part
	}
	if isFilePlatform(it.Platform) {
		sha, err := p.localContentSHA(ctx, it)
		if err != nil {
			return oi, err
		}
		oi.ExternalID = sha
		name := bundleops.BaseName(it.ExternalID)
		if it.SourcePath != "" {
			name = bundleops.BaseName(it.SourcePath)
		}
		oi.SourceName = &name
	}
	if oi.Availability == "" {
		oi.Availability = "unknown"
	}
	if it.ChannelID != "" {
		ch, err := r.ChannelByID(ctx, it.ChannelID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return oi, err
		}
		if err == nil && ch.ExternalID != "" {
			oc := &bundle.OutChannel{ExternalID: bundleops.TruncateRunes(ch.ExternalID, 256)}
			if ch.Title != "" {
				t := bundleops.TruncateRunes(ch.Title, 500)
				oc.Title = &t
			}
			oi.Channel = oc
		}
	}
	if it.PublishedAt != nil {
		d := it.PublishedAt.UTC().Format("2006-01-02")
		oi.PublishedAt = &d
	}
	if it.DurationS != nil {
		d := float64(*it.DurationS)
		oi.DurationS = &d
	}
	if it.OriginalLang != "" && bundle.ValidLang(it.OriginalLang) {
		l := it.OriginalLang
		oi.OriginalLang = &l
	}
	return oi, nil
}

// localContentSHA 回傳本機影音內容的 sha256：還沒算過時（metadata 步驟之前）直接雜湊檔案，不寫回 DB。
func (p *Pipeline) localContentSHA(ctx context.Context, it store.Item) (string, error) {
	if it.ContentSHA256 != "" {
		return it.ContentSHA256, nil
	}
	a := localAdapter{files: p.files, media: p.media, dataDir: p.dataDir}
	f, _, err := a.open(it.SourcePath, it.ExternalID)
	if err != nil {
		return "", invalidf("這部本機影音還沒有算出內容的 sha256，檔案也無法讀取，不能匯出成 bundle。")
	}
	defer f.Close()
	return hashFile(ctx, f)
}

// exportFrames 只留下選中的畫面（BND-R1：不含候選畫面），圖片寫成 artifacts/<frames-id>-<nnn>.jpg。
func (p *Pipeline) exportFrames(itemID string, a store.Artifact, data []byte) ([]byte, []bundle.OutEntry, error) {
	var man framesManifest
	if err := json.Unmarshal(data, &man); err != nil {
		return nil, nil, fmt.Errorf("讀取 frames %s：%w", a.ID, err)
	}
	if !versionPattern.MatchString(a.ID) {
		return nil, nil, fmt.Errorf("frames %s 的 ID 不是版本目錄的格式", a.ID)
	}
	dir := framesDir(p.dataDir, itemID, a.ID)
	var keep []frameCandidate
	var imgs []bundle.OutEntry
	for _, c := range man.Candidates {
		if !c.Selected {
			continue
		}
		if c.N < 1 || c.N > bundleops.MaxBundleFrame {
			return nil, nil, fmt.Errorf("frames %s 的畫面編號 %d 超出範圍", a.ID, c.N)
		}
		path := filepath.Join(dir, frameFile(c.N))
		size, sum, err := bundleops.FileSum(path)
		if err != nil {
			return nil, nil, err
		}
		name := bundleops.FrameName(a.ID, c.N)
		c.File, c.Thumb = name, ""
		keep = append(keep, c)
		imgs = append(imgs, bundle.OutEntry{Path: bundle.ArtifactsDir + name, File: path, SHA256: sum, Size: size})
	}
	man.Candidates = nonNilCandidates(keep)
	body, err := json.Marshal(man)
	return body, imgs, err
}

func (p *Pipeline) leakConfig() bundleops.LeakConfig {
	var roots []string
	if p.files != nil {
		roots = p.files.Roots()
	}
	return bundleops.LeakConfig{
		DataDir:      p.dataDir,
		Roots:        roots,
		Env:          p.env,
		SecretValues: p.secretValues,
	}
}

func (p *Pipeline) leakNeedles(ctx context.Context) (paths, secrets []string, err error) {
	return bundleops.CollectLeakNeedles(ctx, p.leakConfig())
}
