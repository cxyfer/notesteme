package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/bilibili"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

const (
	attachedMediaKey = "attached_media"

	// AttachedKind* 是純字幕項目關聯的媒體來源種類（items.metadata_json.attached_media.kind）。
	AttachedKindLocal    = "local"
	AttachedKindUpload   = "upload"
	AttachedKindYouTube  = "youtube"
	AttachedKindBilibili = "bilibili"
	AttachedKindPodcast  = "podcast"

	// silenceSnapWindowMS 是靜音對齊時吸附 cue 邊界的最大視窗（±500ms）。
	silenceSnapWindowMS int64 = 500
	// maxRetimeOffsetMS 是手動位移的上下限（±24 小時）。
	maxRetimeOffsetMS int64 = 24 * 60 * 60 * 1000
)

// AttachedMedia 記錄純字幕項目（PlatformSubtitle）事後關聯的影音媒體中繼資料。
type AttachedMedia struct {
	Kind       string     `json:"kind"`
	Path       string     `json:"path,omitempty"`
	URL        string     `json:"url,omitempty"`
	Platform   string     `json:"platform,omitempty"`
	ExternalID string     `json:"external_id,omitempty"`
	Part       int        `json:"part,omitempty"`
	SHA256     string     `json:"sha256,omitempty"`
	DurationS  *int       `json:"duration_s,omitempty"`
	HasVideo   bool       `json:"has_video"`
	LocalStat  *localStat `json:"local_stat,omitempty"`
}

// readAttachedMedia 從 items.metadata_json 讀出 attached_media；沒有或無效時回傳 false。
func readAttachedMedia(metadata json.RawMessage) (AttachedMedia, bool) {
	if len(metadata) == 0 {
		return AttachedMedia{}, false
	}
	var wrap struct {
		AttachedMedia *AttachedMedia `json:"attached_media"`
	}
	if err := json.Unmarshal(metadata, &wrap); err != nil || wrap.AttachedMedia == nil || wrap.AttachedMedia.Kind == "" {
		return AttachedMedia{}, false
	}
	return *wrap.AttachedMedia, true
}

// withAttachedMedia 回傳 metadata_json 的副本，將 attached_media 設為 am，其他欄位原樣保留。
func withAttachedMedia(metadata json.RawMessage, am AttachedMedia) (json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if len(metadata) > 0 && json.Unmarshal(metadata, &m) != nil || m == nil {
		m = map[string]json.RawMessage{}
	}
	b, err := json.Marshal(am)
	if err != nil {
		return nil, err
	}
	m[attachedMediaKey] = b
	return json.Marshal(m)
}

// CheckAttachMediaTarget 驗證目標項目存在、不在垃圾桶中，且為純字幕項目（PlatformSubtitle）。
func (p *Pipeline) CheckAttachMediaTarget(ctx context.Context, itemID string) (store.Item, error) {
	it, err := p.st.Read().ItemByID(ctx, itemID)
	if err != nil {
		return store.Item{}, err
	}
	if it.DeletedAt != nil {
		return store.Item{}, &InTrashError{ItemID: it.ID}
	}
	if it.Platform != source.PlatformSubtitle {
		return store.Item{}, invalidf("只有純字幕項目可以關聯媒體。")
	}
	return it, nil
}

// AttachLocalMediaRequest 是關聯本機路徑影音檔的請求。
type AttachLocalMediaRequest struct {
	ItemID       string
	Path         string
	OffsetMS     *int64
	AlignSilence bool
}

// AttachUploadMediaRequest 是關聯上傳影音檔的請求（TmpPath 位於暫存目錄）。
type AttachUploadMediaRequest struct {
	ItemID       string
	Name         string
	TmpPath      string
	SHA256       string
	OffsetMS     *int64
	AlignSilence bool
}

// AttachURLMediaRequest 是關聯線上影片網址（YouTube / Bilibili）的請求。
type AttachURLMediaRequest struct {
	ItemID       string
	URL          string
	OffsetMS     *int64
	AlignSilence bool
}

// RetimeRequest 是重新對齊純字幕項目所有現行字幕時間軸的請求。
type RetimeRequest struct {
	ItemID       string
	OffsetMS     *int64
	AlignSilence bool
}

// RetimeResult 是時間軸對齊的結果。
type RetimeResult struct {
	ItemID       string
	OffsetMS     int64
	AlignSilence bool
	UpdatedCount int
	Artifacts    []string
	Variants     []string
}

func validateOffsetRange(offsetMS *int64) error {
	if offsetMS != nil && (*offsetMS < -maxRetimeOffsetMS || *offsetMS > maxRetimeOffsetMS) {
		return invalidf("offset_ms 超出允許的範圍。")
	}
	return nil
}

func probeDurationPtr(sec float64) *int {
	if sec <= 0 || math.IsNaN(sec) || math.IsInf(sec, 0) {
		return nil
	}
	d := int(math.Round(sec))
	if d < 1 {
		d = 1
	}
	return &d
}

// AttachLocalMedia 驗證本機檔案（經 pathguard 與 ffprobe）並關聯到純字幕項目，視需要同時調整字幕時間軸。
func (p *Pipeline) AttachLocalMedia(ctx context.Context, req AttachLocalMediaRequest) (Detail, error) {
	if err := validateOffsetRange(req.OffsetMS); err != nil {
		return Detail{}, err
	}
	if _, err := p.CheckAttachMediaTarget(ctx, req.ItemID); err != nil {
		return Detail{}, err
	}
	if p.files == nil {
		return Detail{}, localError(msgLocalNoFiles, nil)
	}
	abs, err := p.files.Resolve(req.Path)
	if err != nil {
		return Detail{}, err
	}
	f, fi, err := p.files.Open(abs)
	if err != nil {
		switch {
		case errors.Is(err, pathguard.ErrOutsideRoots):
			return Detail{}, err
		case errors.Is(err, pathguard.ErrNotRegular):
			return Detail{}, invalidf("這個檔案不是一般檔案。")
		case errors.Is(err, os.ErrNotExist):
			return Detail{}, ErrMediaMissing
		}
		return Detail{}, err
	}
	defer f.Close()

	if p.media == nil {
		return Detail{}, &UpstreamError{Msg: msgNoMediaTool, Err: errNoMedia}
	}
	info, err := p.media.Probe(ctx, abs)
	if err != nil {
		if errors.Is(err, media.ErrNotMedia) || ctx.Err() != nil {
			return Detail{}, err
		}
		return Detail{}, &UpstreamError{Msg: upstreamProbeMsg(err), Err: err}
	}
	sha, err := hashFile(ctx, f)
	if err != nil {
		return Detail{}, err
	}
	st := localStat{Size: fi.Size(), MtimeNS: fi.ModTime().UnixNano()}
	am := AttachedMedia{
		Kind:      AttachedKindLocal,
		Path:      abs,
		Platform:  source.PlatformLocal,
		SHA256:    sha,
		DurationS: probeDurationPtr(info.DurationS),
		HasVideo:  info.Kind() == "video",
		LocalStat: &st,
	}
	return p.commitAttachedAndMaybeRetime(ctx, req.ItemID, am, req.OffsetMS, req.AlignSilence)
}

// AttachUploadMedia 驗證暫存上傳檔（ffprobe）並存至 <data>/uploads/<id>/media/<cleanName>（0600），
// 再關聯到純字幕項目，視需要同時調整字幕時間軸。
func (p *Pipeline) AttachUploadMedia(ctx context.Context, req AttachUploadMediaRequest) (Detail, error) {
	if !ValidUploadName(req.Name) {
		return Detail{}, invalidf("檔名不正確。")
	}
	if err := validateOffsetRange(req.OffsetMS); err != nil {
		return Detail{}, err
	}
	it, err := p.CheckAttachMediaTarget(ctx, req.ItemID)
	if err != nil {
		return Detail{}, err
	}
	if p.media == nil || p.dataDir == "" {
		return Detail{}, &UpstreamError{Msg: msgNoMediaTool, Err: errNoMedia}
	}
	info, err := p.media.Probe(ctx, req.TmpPath)
	if err != nil {
		if errors.Is(err, media.ErrNotMedia) || ctx.Err() != nil {
			return Detail{}, err
		}
		return Detail{}, &UpstreamError{Msg: upstreamProbeMsg(err), Err: err}
	}

	mediaDir := filepath.Join(p.dataDir, "uploads", it.ID, "media")
	if err := os.MkdirAll(mediaDir, 0o700); err != nil {
		return Detail{}, err
	}
	cleanName := uniqueMediaFilename(mediaDir, sanitizeMediaName(req.Name))
	destPath := filepath.Join(mediaDir, cleanName)
	if err := moveFile(req.TmpPath, destPath); err != nil {
		return Detail{}, err
	}
	if err := os.Chmod(destPath, 0o600); err != nil {
		_ = os.Remove(destPath)
		return Detail{}, err
	}
	relPath := filepath.ToSlash(filepath.Join("uploads", it.ID, "media", cleanName))
	am := AttachedMedia{
		Kind:      AttachedKindUpload,
		Path:      relPath,
		Platform:  source.PlatformLocal,
		SHA256:    req.SHA256,
		DurationS: probeDurationPtr(info.DurationS),
		HasVideo:  info.Kind() == "video",
	}
	d, err := p.commitAttachedAndMaybeRetime(ctx, it.ID, am, req.OffsetMS, req.AlignSilence)
	if err != nil {
		// 若尚未寫入資料庫（commit 失敗），移除新建的上傳檔；若僅 retime 失敗則媒體已關聯，保留檔案。
		if cur, rerr := p.st.Read().ItemByID(ctx, it.ID); rerr == nil {
			if curAM, ok := readAttachedMedia(cur.Metadata); !ok || curAM.Path != relPath {
				_ = os.Remove(destPath)
			}
		}
		return Detail{}, err
	}
	return d, nil
}

// AttachURLMedia 以 source.Recognize 與平台 Probe 驗證並關聯線上影片網址（YouTube / Bilibili）。
func (p *Pipeline) AttachURLMedia(ctx context.Context, req AttachURLMediaRequest) (Detail, error) {
	if req.AlignSilence {
		return Detail{}, invalidf("靜音對齊只支援本機或上傳的影音檔。")
	}
	if err := validateOffsetRange(req.OffsetMS); err != nil {
		return Detail{}, err
	}
	if _, err := p.CheckAttachMediaTarget(ctx, req.ItemID); err != nil {
		return Detail{}, err
	}
	t, ok := source.Recognize(req.URL)
	if !ok {
		return Detail{}, ErrUnrecognizedURL
	}
	switch t.Kind {
	case source.KindChannel:
		return Detail{}, ErrChannel
	case source.KindPlaylist:
		return Detail{}, invalidf("請提供單一影片的網址，不支援播放清單。")
	}

	var am AttachedMedia
	switch t.Platform {
	case source.PlatformYouTube:
		if p.yt == nil {
			return Detail{}, &NotImplementedError{What: "YouTube 探測"}
		}
		info, err := p.yt.Probe(ctx, t.ExternalID)
		if err != nil {
			return Detail{}, probeFailure(err)
		}
		am = AttachedMedia{
			Kind:       AttachedKindYouTube,
			Platform:   source.PlatformYouTube,
			ExternalID: t.ExternalID,
			URL:        t.URL,
			DurationS:  info.DurationS,
			HasVideo:   true,
		}
	case source.PlatformBilibili:
		if p.bili == nil {
			return Detail{}, &NotImplementedError{What: "Bilibili 探測"}
		}
		part := max(t.Part, 1)
		info, err := p.bili.Probe(ctx, t.ExternalID, part)
		if err != nil {
			return Detail{}, probeFailure(err)
		}
		am = AttachedMedia{
			Kind:       AttachedKindBilibili,
			Platform:   source.PlatformBilibili,
			ExternalID: t.ExternalID,
			Part:       part,
			URL:        bilibili.VideoURL(t.ExternalID, part),
			DurationS:  info.DurationS,
			HasVideo:   true,
		}
	default:
		return Detail{}, ErrUnrecognizedURL
	}
	return p.commitAttachedAndMaybeRetime(ctx, req.ItemID, am, req.OffsetMS, false)
}

func (p *Pipeline) commitAttachedAndMaybeRetime(ctx context.Context, itemID string, am AttachedMedia, offsetMS *int64, alignSilence bool) (Detail, error) {
	var prevUploadPath string
	if err := p.st.Tx(ctx, func(r *store.Repo) error {
		cur, err := r.ItemByID(ctx, itemID)
		if err != nil {
			return err
		}
		if cur.DeletedAt != nil {
			return &InTrashError{ItemID: cur.ID}
		}
		if cur.Platform != source.PlatformSubtitle {
			return invalidf("只有純字幕項目可以關聯媒體。")
		}
		if prev, ok := readAttachedMedia(cur.Metadata); ok && prev.Kind == AttachedKindUpload && prev.Path != "" && prev.Path != am.Path {
			prevUploadPath = prev.Path
		}
		metaJSON, err := withAttachedMedia(cur.Metadata, am)
		if err != nil {
			return err
		}
		return r.UpdateItemMeta(ctx, cur.ID, store.ItemMeta{
			DurationS: am.DurationS,
			Metadata:  metaJSON,
		})
	}); err != nil {
		return Detail{}, err
	}
	if prevUploadPath != "" && p.dataDir != "" {
		// 僅刪除 <data>/uploads/<id>/media/ 底下的舊上傳檔。
		prefix := filepath.ToSlash(filepath.Join("uploads", itemID, "media")) + "/"
		if strings.HasPrefix(prevUploadPath, prefix) {
			_ = os.Remove(filepath.Join(p.dataDir, filepath.FromSlash(prevUploadPath)))
		}
	}
	if alignSilence || (offsetMS != nil && *offsetMS != 0) {
		if _, err := p.RetimeSubtitles(ctx, RetimeRequest{
			ItemID:       itemID,
			OffsetMS:     offsetMS,
			AlignSilence: alignSilence,
		}); err != nil {
			return Detail{}, err
		}
	}
	return p.Item(ctx, itemID)
}

// RetimeSubtitles 在單一原子交易內同步平移／靜音對齊純字幕項目所有現行的 transcript 變體
// （source、normalized、segmented、corrected、translated、proofread 等），並同步更新產出 sha256、大小與搜尋索引。
func (p *Pipeline) RetimeSubtitles(ctx context.Context, req RetimeRequest) (RetimeResult, error) {
	if req.OffsetMS == nil && !req.AlignSilence {
		return RetimeResult{}, invalidf("請指定 offset_ms 或啟用 align_silence。")
	}
	if err := validateOffsetRange(req.OffsetMS); err != nil {
		return RetimeResult{}, err
	}
	var offsetMS int64
	if req.OffsetMS != nil {
		offsetMS = *req.OffsetMS
	}

	it, err := p.st.Read().ItemByID(ctx, req.ItemID)
	if err != nil {
		return RetimeResult{}, err
	}
	if it.DeletedAt != nil {
		return RetimeResult{}, &InTrashError{ItemID: it.ID}
	}
	if it.Platform != source.PlatformSubtitle {
		return RetimeResult{}, invalidf("只有純字幕項目可以重新對齊時間軸。")
	}

	arts, err := p.st.Read().CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil {
		return RetimeResult{}, err
	}
	if len(arts) == 0 {
		return RetimeResult{}, ErrNoTranscript
	}

	type loadedArt struct {
		art store.Artifact
		tr  subtitle.Transcript
	}
	loaded := make([]loadedArt, 0, len(arts))
	var maxEndMS int64
	for _, a := range arts {
		tr, err := p.readTranscriptArtifact(ctx, a)
		if err != nil {
			return RetimeResult{}, err
		}
		for _, c := range tr.Cues {
			maxEndMS = max(maxEndMS, max(0, c.EndMS+offsetMS))
		}
		loaded = append(loaded, loadedArt{art: a, tr: tr})
	}

	var silences []media.Silence
	if req.AlignSilence {
		am, ok := readAttachedMedia(it.Metadata)
		if !ok || (am.Kind != AttachedKindLocal && am.Kind != AttachedKindUpload) || am.Path == "" {
			return RetimeResult{}, invalidf("靜音對齊需要已關聯的本機或上傳影音檔。")
		}
		if p.files == nil {
			return RetimeResult{}, localError(msgLocalNoFiles, nil)
		}
		if p.media == nil {
			return RetimeResult{}, &UpstreamError{Msg: "無法執行 ffmpeg，請確認已安裝（可執行 notesteme doctor）。", Err: errNoMedia}
		}
		mediaPath := am.Path
		if !filepath.IsAbs(mediaPath) {
			mediaPath = filepath.Join(p.dataDir, filepath.FromSlash(mediaPath))
		}
		f, _, err := p.files.Open(mediaPath)
		if err != nil {
			switch {
			case errors.Is(err, pathguard.ErrOutsideRoots):
				return RetimeResult{}, err
			case errors.Is(err, os.ErrNotExist), errors.Is(err, pathguard.ErrNotRegular):
				return RetimeResult{}, ErrMediaMissing
			}
			return RetimeResult{}, err
		}
		_ = f.Close()
		absMedia, err := p.files.Resolve(mediaPath)
		if err != nil {
			return RetimeResult{}, err
		}
		lenS := float64(maxEndMS)/1000 + 1
		if it.DurationS != nil && float64(*it.DurationS)+1 > lenS {
			lenS = float64(*it.DurationS) + 1
		}
		if am.DurationS != nil && float64(*am.DurationS)+1 > lenS {
			lenS = float64(*am.DurationS) + 1
		}
		if lenS < 1 {
			lenS = 1
		}
		silences, err = p.media.Silences(ctx, absMedia, 0, lenS)
		if err != nil {
			if ctx.Err() != nil {
				return RetimeResult{}, ctx.Err()
			}
			if class, ok := errclass.ClassOf(err); ok && class == errclass.ClassNeedsAction {
				return RetimeResult{}, &UpstreamError{Msg: "無法執行 ffmpeg，請確認已安裝（可執行 notesteme doctor）。", Err: err}
			}
			return RetimeResult{}, &UpstreamError{Msg: "ffmpeg 偵測靜音失敗，請稍後再試。", Err: err}
		}
	}

	type preparedArt struct {
		art      store.Artifact
		destPath string
		tmpPath  string
		bakPath  string
		newSHA   string
		newSize  int64
		timings  []string
		swapped  bool
	}
	artDir := filepath.Join(p.dataDir, artifactsDir, it.ID)
	if err := os.MkdirAll(artDir, dirPerm); err != nil {
		return RetimeResult{}, err
	}
	prep := make([]preparedArt, 0, len(loaded))
	cleanupTmp := func() {
		for _, pr := range prep {
			if pr.tmpPath != "" {
				_ = os.Remove(pr.tmpPath)
			}
			if pr.bakPath != "" {
				_ = os.Remove(pr.bakPath)
			}
		}
	}
	defer cleanupTmp()

	for _, la := range loaded {
		tr := la.tr
		tr.Cues = retimeCues(tr.Cues, offsetMS, req.AlignSilence, silences)
		tmpFile, err := os.CreateTemp(artDir, artifactTmpPrefix+"retime-"+la.art.ID+"-*")
		if err != nil {
			return RetimeResult{}, err
		}
		tmpPath := tmpFile.Name()
		sha, size, werr := writeAndHashCues(tmpFile, tr)
		if werr != nil {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
			return RetimeResult{}, werr
		}
		prep = append(prep, preparedArt{
			art:      la.art,
			destPath: filepath.Join(p.dataDir, filepath.FromSlash(la.art.Path)),
			tmpPath:  tmpPath,
			newSHA:   sha,
			newSize:  size,
			timings:  cueTimings(tr.Cues),
		})
	}

	wantSHAs := make(map[string]string, len(prep))
	for _, pr := range prep {
		wantSHAs[pr.art.ID] = pr.art.SHA256
	}

	err = p.st.Tx(ctx, func(r *store.Repo) error {
		curItem, err := r.ItemByID(ctx, it.ID)
		if err != nil {
			return err
		}
		if curItem.DeletedAt != nil {
			return &InTrashError{ItemID: curItem.ID}
		}
		curArts, err := r.CurrentArtifacts(ctx, it.ID, "transcript")
		if err != nil {
			return err
		}
		if len(curArts) != len(wantSHAs) {
			return invalidf("產出在時間軸對齊期間已被更新，請重試。")
		}
		for _, ca := range curArts {
			if wantSHAs[ca.ID] != ca.SHA256 {
				return invalidf("產出在時間軸對齊期間已被更新，請重試。")
			}
		}

		// 先替原有檔案建立備份，再替換檔案並更新資料庫；若交易回復則還原。
		for i := range prep {
			bakFile, berr := os.CreateTemp(artDir, artifactTmpPrefix+"bak-"+prep[i].art.ID+"-*")
			if berr != nil {
				return berr
			}
			bakPath := bakFile.Name()
			_ = bakFile.Close()
			_ = os.Remove(bakPath)
			if err := linkOrCopy(prep[i].destPath, bakPath); err != nil {
				return err
			}
			prep[i].bakPath = bakPath
		}
		for i := range prep {
			if err := os.Rename(prep[i].tmpPath, prep[i].destPath); err != nil {
				return err
			}
			prep[i].tmpPath = ""
			prep[i].swapped = true
			if err := r.UpdateTranscriptMetrics(ctx, prep[i].art.ID, prep[i].newSHA, prep[i].newSize, prep[i].timings); err != nil {
				return err
			}
		}
		seenLangs := map[string]bool{}
		for _, pr := range prep {
			if seenLangs[pr.art.Lang] {
				continue
			}
			seenLangs[pr.art.Lang] = true
			if err := r.ReindexTranscriptLang(ctx, it.ID, pr.art.Lang); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// 交易失敗：將已替換的檔案還原為備份版本。
		for _, pr := range prep {
			if pr.swapped && pr.bakPath != "" {
				_ = os.Rename(pr.bakPath, pr.destPath)
			}
		}
		return RetimeResult{}, err
	}

	if d, derr := os.Open(artDir); derr == nil {
		_ = d.Sync()
		_ = d.Close()
	}

	res := RetimeResult{
		ItemID:       it.ID,
		OffsetMS:     offsetMS,
		AlignSilence: req.AlignSilence,
		UpdatedCount: len(prep),
		Artifacts:    make([]string, 0, len(prep)),
	}
	seenVar := map[string]bool{}
	for _, pr := range prep {
		res.Artifacts = append(res.Artifacts, pr.art.ID)
		if !seenVar[pr.art.Variant] {
			seenVar[pr.art.Variant] = true
			res.Variants = append(res.Variants, pr.art.Variant)
		}
	}
	return res, nil
}

func writeAndHashCues(f *os.File, tr subtitle.Transcript) (sha string, size int64, err error) {
	cw, err := renderAndHashCues(f, tr)
	if err != nil {
		return "", 0, err
	}
	if err := f.Sync(); err != nil {
		return "", 0, err
	}
	if err := f.Close(); err != nil {
		return "", 0, err
	}
	return cw.sha, cw.n, nil
}

type hashCount struct {
	sha string
	n   int64
}

func renderAndHashCues(w io.Writer, tr subtitle.Transcript) (hashCount, error) {
	h := sha256.New()
	cw := &countWriter{w: io.MultiWriter(w, h)}
	if err := subtitle.RenderCuesJSON(cw, tr); err != nil {
		return hashCount{}, fmt.Errorf("寫入產出檔：%w", err)
	}
	return hashCount{sha: hex.EncodeToString(h.Sum(nil)), n: cw.n}, nil
}

// retimeCues 對所有字幕句套用常數位移（下限為 0）與可選的靜音邊界吸附（±500ms），維持單調遞增順序。
func retimeCues(in []subtitle.Cue, offsetMS int64, alignSilence bool, silences []media.Silence) []subtitle.Cue {
	out := make([]subtitle.Cue, len(in))
	for i, c := range in {
		nc := c
		if len(c.Words) > 0 {
			nc.Words = slices.Clone(c.Words)
		}
		if offsetMS != 0 {
			nc.StartMS = max(0, c.StartMS+offsetMS)
			nc.EndMS = max(nc.StartMS, c.EndMS+offsetMS)
		}
		if i > 0 && nc.StartMS < out[i-1].StartMS {
			nc.StartMS = out[i-1].StartMS
			nc.EndMS = max(nc.EndMS, nc.StartMS)
		}
		if offsetMS != 0 && len(nc.Words) > 0 {
			for w := range nc.Words {
				ws := clampMS(nc.Words[w].StartMS+offsetMS, nc.StartMS, nc.EndMS)
				if w > 0 && ws < nc.Words[w-1].StartMS {
					ws = nc.Words[w-1].StartMS
				}
				we := clampMS(nc.Words[w].EndMS+offsetMS, ws, nc.EndMS)
				nc.Words[w].StartMS = ws
				nc.Words[w].EndMS = we
			}
		}
		if alignSilence && len(silences) > 0 {
			origStart, origEnd := nc.StartMS, nc.EndMS
			newStart, newEnd := origStart, origEnd
			snappedStart, snappedEnd := false, false

			if target, ok := nearestSilenceBoundary(silences, origStart, true, silenceSnapWindowMS); ok {
				minAllowed := int64(0)
				if i > 0 {
					minAllowed = out[i-1].StartMS
					if c.StartMS >= in[i-1].EndMS && out[i-1].EndMS > minAllowed {
						minAllowed = out[i-1].EndMS
					}
				}
				if target >= minAllowed {
					newStart = target
					snappedStart = true
				}
			}
			if target, ok := nearestSilenceBoundary(silences, origEnd, false, silenceSnapWindowMS); ok {
				newEnd = target
				snappedEnd = true
			}

			switch {
			case newEnd > newStart || (origEnd == origStart && newEnd == newStart):
				nc.StartMS, nc.EndMS = newStart, newEnd
			case snappedStart && origEnd > newStart:
				nc.StartMS = newStart
				snappedEnd = false
			case snappedEnd && newEnd > origStart:
				nc.EndMS = newEnd
				snappedStart = false
			default:
				snappedStart, snappedEnd = false, false
			}
			if snappedStart || snappedEnd {
				nc.Timing = subtitle.TimingSilence
			}
			if len(nc.Words) > 0 {
				for w := range nc.Words {
					ws := clampMS(nc.Words[w].StartMS, nc.StartMS, nc.EndMS)
					if w > 0 && ws < nc.Words[w-1].StartMS {
						ws = nc.Words[w-1].StartMS
					}
					we := clampMS(nc.Words[w].EndMS, ws, nc.EndMS)
					nc.Words[w].StartMS = ws
					nc.Words[w].EndMS = we
				}
			}
		}
		out[i] = nc
	}
	return out
}

func nearestSilenceBoundary(silences []media.Silence, targetMS int64, isCueStart bool, windowMS int64) (int64, bool) {
	best := int64(0)
	bestDist := windowMS + 1
	found := false
	for _, s := range silences {
		cand := int64(math.Round(s.StartS * 1000))
		if isCueStart {
			cand = int64(math.Round(s.EndS * 1000))
		}
		if cand < 0 {
			cand = 0
		}
		d := targetMS - cand
		if d < 0 {
			d = -d
		}
		if d <= windowMS && (!found || d < bestDist) {
			best = cand
			bestDist = d
			found = true
		}
	}
	return best, found
}

func clampMS(v, lo, hi int64) int64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// sanitizeMediaName 清理關聯媒體上傳檔名，移除路徑分隔符與控制字元並保留安全副檔名。
func sanitizeMediaName(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if len(ext) < 2 || len(ext) > 12 {
		ext = ""
	} else {
		for _, r := range ext[1:] {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9') {
				ext = ""
				break
			}
		}
	}
	stem := strings.TrimSuffix(name, filepath.Ext(name))
	var b strings.Builder
	for _, r := range stem {
		switch {
		case r == '/' || r == '\\' || r == 0 || unicode.IsControl(r):
			continue
		case r == '<' || r == '>' || r == ':' || r == '"' || r == '|' || r == '?' || r == '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}
	cleanStem := strings.TrimLeft(strings.TrimSpace(b.String()), ".")
	if cleanStem == "" || cleanStem == "." || cleanStem == ".." {
		cleanStem = "media"
	}
	maxStem := MaxUploadNameBytes - len(ext)
	if len(cleanStem) > maxStem {
		cleanStem = cleanStem[:maxStem]
	}
	return cleanStem + ext
}

// uniqueMediaFilename 在 dir 內產生不撞名的檔名（必要時在副檔名前加 -2、-3）。
func uniqueMediaFilename(dir, cleanName string) string {
	ext := filepath.Ext(cleanName)
	stem := strings.TrimSuffix(cleanName, ext)
	for n := 1; ; n++ {
		cand := cleanName
		if n > 1 {
			cand = fmt.Sprintf("%s-%d%s", stem, n, ext)
		}
		if _, err := os.Lstat(filepath.Join(dir, cand)); errors.Is(err, os.ErrNotExist) {
			return cand
		}
	}
}

func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	_ = os.Remove(src)
	return nil
}
