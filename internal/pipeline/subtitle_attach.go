package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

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
	retimeOpsKey     = "retime_ops"

	// AttachedKind* 是純字幕項目關聯的媒體來源種類（items.metadata_json.attached_media.kind）。
	AttachedKindLocal    = "local"
	AttachedKindUpload   = "upload"
	AttachedKindYouTube  = "youtube"
	AttachedKindBilibili = "bilibili"

	// CodeRetimeStageActive 表示仍有字幕處理步驟進行中，暫不能重對齊時間軸（409）。
	CodeRetimeStageActive = "retime_stage_active"
	// CodeRetimeConflict 表示產出或關聯媒體在重對齊期間已被並行更新（409）。
	CodeRetimeConflict = "retime_conflict"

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

func attachedMediaEqual(a, b AttachedMedia) bool {
	return reflect.DeepEqual(a, b)
}

// RetimeOp 記錄一次在純字幕項目上執行的時間軸調整，供備份還原重建 source 字幕時重播（OPS-R1）。
type RetimeOp struct {
	OffsetMS         int64           `json:"offset_ms,omitempty"`
	AlignSilence     bool            `json:"align_silence,omitempty"`
	Silences         []media.Silence `json:"silences,omitempty"`
	SilencesCaptured bool            `json:"silences_captured,omitempty"`
}

func readRetimeOps(metadata json.RawMessage) []RetimeOp {
	if len(metadata) == 0 {
		return nil
	}
	var wrap struct {
		Ops []RetimeOp `json:"retime_ops"`
	}
	if err := json.Unmarshal(metadata, &wrap); err != nil || len(wrap.Ops) == 0 {
		return nil
	}
	return wrap.Ops
}

func withRetimeOps(metadata json.RawMessage, ops []RetimeOp) (json.RawMessage, error) {
	m := map[string]json.RawMessage{}
	if len(metadata) > 0 && json.Unmarshal(metadata, &m) != nil || m == nil {
		m = map[string]json.RawMessage{}
	}
	if len(ops) == 0 {
		delete(m, retimeOpsKey)
	} else {
		b, err := json.Marshal(ops)
		if err != nil {
			return nil, err
		}
		m[retimeOpsKey] = b
	}
	return json.Marshal(m)
}

func attachedMediaCacheKey(metadata json.RawMessage) string {
	am, ok := readAttachedMedia(metadata)
	if !ok {
		return ""
	}
	raw := fmt.Sprintf("attached:%s|%s|%s|%s|%d", am.Kind, am.SHA256, am.Platform, am.ExternalID, am.Part)
	return sha256Hex([]byte(raw))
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
	d, _, err := p.commitAttachedAndMaybeRetime(ctx, req.ItemID, am, req.OffsetMS, req.AlignSilence)
	return d, err
}

// AttachUploadMedia 驗證暫存上傳檔（ffprobe）並存至兩層路徑 <data>/uploads/<id>/<cleanName>（0600，供備份／還原），
// 再在單一原子交易內關聯到純字幕項目並視需要調整字幕時間軸。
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

	uploadDir := filepath.Join(p.dataDir, "uploads", it.ID)
	if err := os.MkdirAll(uploadDir, dirPerm); err != nil {
		return Detail{}, err
	}
	cleanName, destPath, err := reserveAndSaveUpload(uploadDir, req.Name, req.TmpPath)
	if err != nil {
		return Detail{}, err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(destPath)
		}
	}()

	relPath := filepath.ToSlash(filepath.Join("uploads", it.ID, cleanName))
	am := AttachedMedia{
		Kind:      AttachedKindUpload,
		Path:      relPath,
		Platform:  source.PlatformLocal,
		SHA256:    req.SHA256,
		DurationS: probeDurationPtr(info.DurationS),
		HasVideo:  info.Kind() == "video",
	}
	d, txCommitted, err := p.commitAttachedAndMaybeRetime(ctx, it.ID, am, req.OffsetMS, req.AlignSilence)
	if txCommitted {
		committed = true
	}
	if err != nil {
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
	case source.KindVideo, source.KindFeed:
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
	d, _, err := p.commitAttachedAndMaybeRetime(ctx, req.ItemID, am, req.OffsetMS, false)
	return d, err
}

func (p *Pipeline) commitAttachedAndMaybeRetime(ctx context.Context, itemID string, am AttachedMedia, offsetMS *int64, alignSilence bool) (Detail, bool, error) {
	needRetime := alignSilence || (offsetMS != nil && *offsetMS != 0)
	var plan *retimePlan
	if needRetime {
		it, err := p.CheckAttachMediaTarget(ctx, itemID)
		if err != nil {
			return Detail{}, false, err
		}
		var off int64
		if offsetMS != nil {
			off = *offsetMS
		}
		plan, err = p.prepareRetime(ctx, it, off, alignSilence, &am)
		if err != nil {
			return Detail{}, false, err
		}
		defer plan.cleanupOnAbort()
	}

	var prevUploadPath, origSourcePath string
	if err := p.st.TxDurable(ctx, func(r *store.Repo) error {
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
		origSourcePath = cur.SourcePath
		if prev, hasPrev := readAttachedMedia(cur.Metadata); hasPrev && !attachedMediaEqual(prev, am) {
			activeFrames, err := hasActiveStageWork(ctx, r, cur.ID, []string{StageFrames})
			if err != nil {
				return err
			}
			if activeFrames {
				return &TaskStateError{Code: CodeRetimeStageActive, Msg: "目前仍有畫面擷取步驟在執行或等待中，請完成後再更換媒體。"}
			}
			// 更換關聯媒體時撤下舊媒體產生的現行 frames 產出，避免詳情頁或 reuse_candidates 沿用舊圖。
			if err := r.WithdrawArtifacts(ctx, cur.ID, KindFrames, KindFrames, nil); err != nil {
				return err
			}
			if prev.Kind == AttachedKindUpload && prev.Path != "" && prev.Path != am.Path {
				prevUploadPath = prev.Path
			}
		}
		if plan != nil {
			if err := applyRetimeTx(ctx, r, cur, plan, true); err != nil {
				return err
			}
		}
		metaJSON, err := withAttachedMedia(cur.Metadata, am)
		if err != nil {
			return err
		}
		durS := am.DurationS
		if plan != nil {
			ops := append(readRetimeOps(cur.Metadata), RetimeOp{
				OffsetMS:         plan.offsetMS,
				AlignSilence:     plan.alignSilence,
				Silences:         plan.silences,
				SilencesCaptured: plan.alignSilence,
			})
			metaJSON, err = withRetimeOps(metaJSON, ops)
			if err != nil {
				return err
			}
			if durS == nil && plan.durS != nil {
				durS = plan.durS
			}
		}
		return r.UpdateItemMeta(ctx, cur.ID, store.ItemMeta{
			DurationS: durS,
			Metadata:  metaJSON,
		})
	}); err != nil {
		return Detail{}, false, err
	}

	// 資料庫交易已提交：先執行舊檔清理並保證 AttachUploadMedia 認定檔案已入庫（即使後續 p.Item 失敗）。
	if plan != nil {
		plan.commitCleanup()
	}
	if prevUploadPath != "" && prevUploadPath != origSourcePath && p.dataDir != "" {
		p.removeAttachedUpload(itemID, prevUploadPath)
	}
	d, err := p.Item(ctx, itemID)
	return d, true, err
}

func (p *Pipeline) removeAttachedUpload(itemID, relPath string) {
	// 僅刪除 <data>/uploads/<id>/<name>（兩層路徑）底下的舊上傳媒體；備份快照期間延後刪除。
	clean := filepath.ToSlash(filepath.Clean(relPath))
	prefix := "uploads/" + itemID + "/"
	if !strings.HasPrefix(clean, prefix) || strings.Contains(clean[len(prefix):], "/") {
		return
	}
	abs := filepath.Join(p.dataDir, filepath.FromSlash(clean))
	if p.uploadHolds.deferUploadFile(abs) {
		return
	}
	_ = os.Remove(abs)
}

// RetimeSubtitles 在單一原子交易內同步平移／靜音對齊純字幕項目所有現行的 transcript 變體
// （source、normalized、segmented、corrected、translated、proofread 等），先寫入新的不可變產出檔，
// 再於交易內切換 path／sha256／size／timings_json／retimed_at 與全文搜尋索引，最後清理舊檔。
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

	plan, err := p.prepareRetime(ctx, it, offsetMS, req.AlignSilence, nil)
	if err != nil {
		return RetimeResult{}, err
	}
	defer plan.cleanupOnAbort()

	if err := p.st.TxDurable(ctx, func(r *store.Repo) error {
		curItem, err := r.ItemByID(ctx, it.ID)
		if err != nil {
			return err
		}
		if curItem.DeletedAt != nil {
			return &InTrashError{ItemID: curItem.ID}
		}
		if curItem.Platform != source.PlatformSubtitle {
			return invalidf("只有純字幕項目可以重新對齊時間軸。")
		}
		if plan.checkAttached {
			curAM, ok := readAttachedMedia(curItem.Metadata)
			if !ok || !attachedMediaEqual(curAM, plan.wantAM) {
				return &TaskStateError{Code: CodeRetimeConflict, Msg: "關聯媒體在時間軸對齊期間已被更新，請重試。"}
			}
		}
		return applyRetimeTx(ctx, r, curItem, plan, false)
	}); err != nil {
		return RetimeResult{}, err
	}

	plan.commitCleanup()

	res := RetimeResult{
		ItemID:       it.ID,
		OffsetMS:     offsetMS,
		AlignSilence: req.AlignSilence,
		UpdatedCount: len(plan.prep),
		Artifacts:    make([]string, 0, len(plan.prep)),
	}
	seenVar := map[string]bool{}
	for _, pr := range plan.prep {
		res.Artifacts = append(res.Artifacts, pr.art.ID)
		if !seenVar[pr.art.Variant] {
			seenVar[pr.art.Variant] = true
			res.Variants = append(res.Variants, pr.art.Variant)
		}
	}
	return res, nil
}

type preparedRetimeArt struct {
	art     store.Artifact
	oldPath string
	newRel  string
	newPath string
	newSHA  string
	newSize int64
	timings []string
}

type preparedChaptersArt struct {
	art     store.Artifact
	oldPath string
	newRel  string
	newPath string
	newSHA  string
	newSize int64
}

type retimePlan struct {
	artDir        string
	offsetMS      int64
	alignSilence  bool
	silences      []media.Silence
	durS          *int
	prep          []preparedRetimeArt
	supPrep       *preparedRetimeArt
	chap          *preparedChaptersArt
	hadChap       bool
	wantChapID    string
	wantChapSHA   string
	wantSHAs      map[string]string
	checkAttached bool
	wantAM        AttachedMedia
	committed     bool
}

func (pl *retimePlan) cleanupOnAbort() {
	if pl.committed {
		return
	}
	for _, pr := range pl.prep {
		if pr.newPath != "" {
			_ = os.Remove(pr.newPath)
		}
	}
	if pl.supPrep != nil && pl.supPrep.newPath != "" {
		_ = os.Remove(pl.supPrep.newPath)
	}
	if pl.chap != nil && pl.chap.newPath != "" {
		_ = os.Remove(pl.chap.newPath)
	}
}

func (pl *retimePlan) commitCleanup() {
	pl.committed = true
	if d, err := os.Open(pl.artDir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	for _, pr := range pl.prep {
		if pr.oldPath != "" && pr.oldPath != pr.newPath {
			_ = os.Remove(pr.oldPath)
		}
	}
	if pl.supPrep != nil && pl.supPrep.oldPath != "" && pl.supPrep.oldPath != pl.supPrep.newPath {
		_ = os.Remove(pl.supPrep.oldPath)
	}
	if pl.chap != nil && pl.chap.oldPath != "" && pl.chap.oldPath != pl.chap.newPath {
		_ = os.Remove(pl.chap.oldPath)
	}
}

func detectAttachedSilences(ctx context.Context, files *pathguard.Guard, mediaTool *media.Tool, dataDir string, itemDurS *int, am AttachedMedia, maxEndMS int64) ([]media.Silence, error) {
	if (am.Kind != AttachedKindLocal && am.Kind != AttachedKindUpload) || am.Path == "" {
		return nil, invalidf("靜音對齊需要已關聯的本機或上傳影音檔。")
	}
	if files == nil {
		return nil, localError(msgLocalNoFiles, nil)
	}
	if mediaTool == nil {
		return nil, &UpstreamError{Msg: "無法執行 ffmpeg，請確認已安裝（可執行 notesteme doctor）。", Err: errNoMedia}
	}
	mediaPath := am.Path
	if !filepath.IsAbs(mediaPath) {
		mediaPath = filepath.Join(dataDir, filepath.FromSlash(mediaPath))
	}
	f, _, err := files.Open(mediaPath)
	if err != nil {
		switch {
		case errors.Is(err, pathguard.ErrOutsideRoots):
			return nil, err
		case errors.Is(err, os.ErrNotExist), errors.Is(err, pathguard.ErrNotRegular):
			return nil, ErrMediaMissing
		}
		return nil, err
	}
	_ = f.Close()
	absMedia, err := files.Resolve(mediaPath)
	if err != nil {
		return nil, err
	}
	lenS := float64(maxEndMS)/1000 + 1
	if itemDurS != nil && float64(*itemDurS)+1 > lenS {
		lenS = float64(*itemDurS) + 1
	}
	if am.DurationS != nil && float64(*am.DurationS)+1 > lenS {
		lenS = float64(*am.DurationS) + 1
	}
	if lenS < 1 {
		lenS = 1
	}
	silences, err := mediaTool.Silences(ctx, absMedia, 0, lenS)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if class, ok := errclass.ClassOf(err); ok && class == errclass.ClassNeedsAction {
			return nil, &UpstreamError{Msg: "無法執行 ffmpeg，請確認已安裝（可執行 notesteme doctor）。", Err: err}
		}
		return nil, &UpstreamError{Msg: "ffmpeg 偵測靜音失敗，請稍後再試。", Err: err}
	}
	return silences, nil
}

func replayRetimeOps(ctx context.Context, files *pathguard.Guard, mediaTool *media.Tool, dataDir string, it store.Item, cues []subtitle.Cue, ops []RetimeOp) []subtitle.Cue {
	if len(ops) == 0 || len(cues) == 0 {
		return cues
	}
	var fallbackSilences []media.Silence
	needFallback := false
	var maxEndMS int64
	for _, c := range cues {
		maxEndMS = max(maxEndMS, c.EndMS)
	}
	var totalPosOffset int64
	for _, op := range ops {
		if op.AlignSilence && !op.SilencesCaptured && len(op.Silences) == 0 {
			needFallback = true
		}
		if op.OffsetMS > 0 {
			totalPosOffset += op.OffsetMS
		}
	}
	if needFallback {
		if am, ok := readAttachedMedia(it.Metadata); ok {
			if s, err := detectAttachedSilences(ctx, files, mediaTool, dataDir, it.DurationS, am, maxEndMS+totalPosOffset); err == nil {
				fallbackSilences = s
			}
		}
	}
	out := cues
	for _, op := range ops {
		sil := op.Silences
		if op.AlignSilence && !op.SilencesCaptured && len(sil) == 0 {
			sil = fallbackSilences
		}
		out = retimeCues(out, op.OffsetMS, op.AlignSilence && len(sil) > 0, sil)
	}
	return out
}

func (p *Pipeline) prepareRetime(ctx context.Context, it store.Item, offsetMS int64, alignSilence bool, overrideAM *AttachedMedia) (*retimePlan, error) {
	arts, err := p.st.Read().CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil {
		return nil, err
	}
	if len(arts) == 0 {
		return nil, ErrNoTranscript
	}
	chapArt, hasChap, err := p.currentChaptersArtifact(ctx, it.ID)
	if err != nil {
		return nil, err
	}

	type loadedArt struct {
		art store.Artifact
		tr  subtitle.Transcript
	}
	loaded := make([]loadedArt, 0, len(arts))
	currentIDs := make(map[string]bool, len(arts))
	var maxPreSilenceEndMS int64
	for _, a := range arts {
		currentIDs[a.ID] = true
		tr, err := p.readTranscriptArtifact(ctx, a)
		if err != nil {
			return nil, err
		}
		for _, c := range tr.Cues {
			maxPreSilenceEndMS = max(maxPreSilenceEndMS, max(0, c.EndMS+offsetMS))
		}
		loaded = append(loaded, loadedArt{art: a, tr: tr})
	}

	// 若現行 LLM chapters 的父字幕已被取代，將該父字幕一併納入重對齊計畫，確保連續 retime 時仍能累積位移。
	var (
		chapDoc    Chapters
		hasLLMChap bool
		supLoaded  *loadedArt
	)
	if hasChap {
		doc, ok, derr := p.ItemChapters(ctx, it.ID)
		if derr == nil && ok && doc.Origin == ChapterOriginLLM && len(doc.Chapters) > 0 {
			chapDoc = doc
			hasLLMChap = true
			hasCurrentParent := false
			for _, pid := range chapArt.Parents {
				if currentIDs[pid] {
					hasCurrentParent = true
					break
				}
			}
			if !hasCurrentParent {
				for _, pid := range chapArt.Parents {
					pArt, perr := p.st.Read().Artifact(ctx, pid)
					if perr != nil || pArt.Kind != "transcript" || pArt.ItemID != it.ID {
						continue
					}
					pTr, trErr := p.readTranscriptArtifact(ctx, pArt)
					if trErr != nil || len(pTr.Cues) == 0 {
						continue
					}
					for _, c := range pTr.Cues {
						maxPreSilenceEndMS = max(maxPreSilenceEndMS, max(0, c.EndMS+offsetMS))
					}
					supLoaded = &loadedArt{art: pArt, tr: pTr}
					break
				}
			}
		}
	}

	var (
		silences      []media.Silence
		wantAM        AttachedMedia
		checkAttached bool
		mediaDurS     *int
	)
	if overrideAM != nil && overrideAM.DurationS != nil {
		mediaDurS = overrideAM.DurationS
	} else if overrideAM == nil {
		if am, ok := readAttachedMedia(it.Metadata); ok && am.DurationS != nil {
			mediaDurS = am.DurationS
		}
	}
	if alignSilence {
		var am AttachedMedia
		var ok bool
		if overrideAM != nil {
			am, ok = *overrideAM, true
		} else {
			am, ok = readAttachedMedia(it.Metadata)
			wantAM, checkAttached = am, true
		}
		if !ok {
			return nil, invalidf("靜音對齊需要已關聯的本機或上傳影音檔。")
		}
		silences, err = detectAttachedSilences(ctx, p.files, p.media, p.dataDir, it.DurationS, am, maxPreSilenceEndMS)
		if err != nil {
			return nil, err
		}
	}

	artDir := filepath.Join(p.dataDir, artifactsDir, it.ID)
	if err := os.MkdirAll(artDir, dirPerm); err != nil {
		return nil, err
	}

	plan := &retimePlan{
		artDir:        artDir,
		offsetMS:      offsetMS,
		alignSilence:  alignSilence,
		silences:      silences,
		prep:          make([]preparedRetimeArt, 0, len(loaded)),
		hadChap:       hasChap,
		wantChapID:    chapArt.ID,
		wantChapSHA:   chapArt.SHA256,
		wantSHAs:      make(map[string]string, len(loaded)),
		checkAttached: checkAttached,
		wantAM:        wantAM,
	}
	retimedByID := make(map[string][]subtitle.Cue, len(loaded))
	var maxRetimedEndMS int64
	for _, la := range loaded {
		tr := la.tr
		tr.Cues = retimeCues(tr.Cues, offsetMS, alignSilence, silences)
		retimedByID[la.art.ID] = tr.Cues
		for _, c := range tr.Cues {
			maxRetimedEndMS = max(maxRetimedEndMS, c.EndMS)
		}
		newID := la.art.ID + "-rt-" + store.NewID()
		newRel, sha, size, werr := writeArtifactFile(p.dataDir, it.ID, newID, func(w io.Writer) error {
			return subtitle.RenderCuesJSON(w, tr)
		})
		if werr != nil {
			plan.cleanupOnAbort()
			return nil, werr
		}
		plan.prep = append(plan.prep, preparedRetimeArt{
			art:     la.art,
			oldPath: filepath.Join(p.dataDir, filepath.FromSlash(la.art.Path)),
			newRel:  newRel,
			newPath: filepath.Join(p.dataDir, filepath.FromSlash(newRel)),
			newSHA:  sha,
			newSize: size,
			timings: cueTimings(tr.Cues),
		})
		plan.wantSHAs[la.art.ID] = la.art.SHA256
	}
	if supLoaded != nil {
		tr := supLoaded.tr
		tr.Cues = retimeCues(tr.Cues, offsetMS, alignSilence, silences)
		retimedByID[supLoaded.art.ID] = tr.Cues
		newID := supLoaded.art.ID + "-rt-" + store.NewID()
		newRel, sha, size, werr := writeArtifactFile(p.dataDir, it.ID, newID, func(w io.Writer) error {
			return subtitle.RenderCuesJSON(w, tr)
		})
		if werr != nil {
			plan.cleanupOnAbort()
			return nil, werr
		}
		plan.supPrep = &preparedRetimeArt{
			art:     supLoaded.art,
			oldPath: filepath.Join(p.dataDir, filepath.FromSlash(supLoaded.art.Path)),
			newRel:  newRel,
			newPath: filepath.Join(p.dataDir, filepath.FromSlash(newRel)),
			newSHA:  sha,
			newSize: size,
			timings: cueTimings(tr.Cues),
		}
	}
	plan.durS = probeDurationPtr(float64(maxRetimedEndMS) / 1000)

	// 同步 LLM 章節（CHAP-R5）：依 cue 句號對齊新字幕起點並寫成新不可變檔案。
	if hasLLMChap {
		var cues []subtitle.Cue
		for _, pid := range chapArt.Parents {
			if found, ok := retimedByID[pid]; ok && len(found) > 0 {
				cues = found
				break
			}
		}
		if len(cues) > 0 {
			for i := range chapDoc.Chapters {
				if q := chapDoc.Chapters[i].Cue; q >= 1 && q <= len(cues) {
					chapDoc.Chapters[i].StartMS = cues[q-1].StartMS
				}
				chapDoc.Chapters[i].EndMS = 0
			}
			durMS := maxRetimedEndMS
			if mediaDurS != nil && *mediaDurS > 0 && int64(*mediaDurS)*1000 > durMS {
				durMS = int64(*mediaDurS) * 1000
			}
			lastEnd := cues[len(cues)-1].EndMS
			fillChapterEnds(chapDoc.Chapters, durMS, lastEnd)
			body, merr := json.Marshal(chapDoc)
			if merr != nil {
				plan.cleanupOnAbort()
				return nil, merr
			}
			chapNewID := chapArt.ID + "-rt-" + store.NewID()
			newRel, sha, size, werr := writeArtifactFile(p.dataDir, it.ID, chapNewID, func(w io.Writer) error {
				_, e := w.Write(body)
				return e
			})
			if werr != nil {
				plan.cleanupOnAbort()
				return nil, werr
			}
			plan.chap = &preparedChaptersArt{
				art:     chapArt,
				oldPath: filepath.Join(p.dataDir, filepath.FromSlash(chapArt.Path)),
				newRel:  newRel,
				newPath: filepath.Join(p.dataDir, filepath.FromSlash(newRel)),
				newSHA:  sha,
				newSize: size,
			}
		}
	}
	return plan, nil
}

var retimeBlockedStages = []string{
	StageTranscript,
	StageNormalize,
	StageSegment,
	StageCorrect,
	StageTranslate,
	StageProofread,
	StageChapters,
}

func hasActiveStageWork(ctx context.Context, r *store.Repo, itemID string, stages []string) (bool, error) {
	runs, err := r.StageRunsByItem(ctx, itemID)
	if err != nil {
		return false, err
	}
	latest := latestRuns(runs)
	for _, st := range stages {
		sr, ok := latest[st]
		if !ok {
			continue
		}
		if sr.Status == store.StatusRunning || sr.Status == store.StatusAwaitingAgent {
			return true, nil
		}
		if !stageStopped(sr.Status) {
			n, err := r.CountUnfinishedStageRunTasks(ctx, sr.ID)
			if err != nil {
				return false, err
			}
			if n > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

func applyRetimeTx(ctx context.Context, r *store.Repo, curItem store.Item, plan *retimePlan, skipMetaWrite bool) error {
	active, err := hasActiveStageWork(ctx, r, curItem.ID, retimeBlockedStages)
	if err != nil {
		return err
	}
	if active {
		return &TaskStateError{Code: CodeRetimeStageActive, Msg: "目前仍有字幕處理步驟在執行或等待中，請完成後再對齊時間軸。"}
	}

	curArts, err := r.CurrentArtifacts(ctx, curItem.ID, "transcript")
	if err != nil {
		return err
	}
	if len(curArts) != len(plan.wantSHAs) {
		return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
	}
	for _, ca := range curArts {
		if plan.wantSHAs[ca.ID] != ca.SHA256 {
			return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
		}
	}

	now := r.Now()
	chaps, err := r.CurrentArtifacts(ctx, curItem.ID, KindChapters)
	if err != nil {
		return err
	}
	if plan.chap != nil {
		if len(chaps) == 0 || chaps[len(chaps)-1].ID != plan.chap.art.ID || chaps[len(chaps)-1].SHA256 != plan.chap.art.SHA256 {
			return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
		}
		if err := r.UpdateRetimedArtifactFile(ctx, plan.chap.art.ID, plan.chap.newRel, plan.chap.newSHA, plan.chap.newSize, now); err != nil {
			return err
		}
	} else if !plan.hadChap {
		if len(chaps) > 0 {
			return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
		}
	} else if len(chaps) == 0 || chaps[len(chaps)-1].ID != plan.wantChapID || chaps[len(chaps)-1].SHA256 != plan.wantChapSHA {
		return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
	}

	if plan.supPrep != nil {
		curSup, err := r.Artifact(ctx, plan.supPrep.art.ID)
		if err != nil || curSup.ItemID != curItem.ID || curSup.SHA256 != plan.supPrep.art.SHA256 {
			return &TaskStateError{Code: CodeRetimeConflict, Msg: "產出在時間軸對齊期間已被更新，請重試。"}
		}
		if err := r.UpdateTranscriptMetrics(ctx, plan.supPrep.art.ID, plan.supPrep.newRel, plan.supPrep.newSHA, plan.supPrep.newSize, plan.supPrep.timings, now); err != nil {
			return err
		}
	}

	seenLangs := map[string]bool{}
	for _, pr := range plan.prep {
		if err := r.UpdateTranscriptMetrics(ctx, pr.art.ID, pr.newRel, pr.newSHA, pr.newSize, pr.timings, now); err != nil {
			return err
		}
		seenLangs[pr.art.Lang] = true
	}
	for lang := range seenLangs {
		if err := r.ReindexTranscriptLang(ctx, curItem.ID, lang); err != nil {
			return err
		}
	}
	if err := r.ClearItemStageCacheKeys(ctx, curItem.ID); err != nil {
		return err
	}

	if !skipMetaWrite {
		ops := append(readRetimeOps(curItem.Metadata), RetimeOp{
			OffsetMS:         plan.offsetMS,
			AlignSilence:     plan.alignSilence,
			Silences:         plan.silences,
			SilencesCaptured: plan.alignSilence,
		})
		metaJSON, err := withRetimeOps(curItem.Metadata, ops)
		if err != nil {
			return err
		}
		var durS *int
		if am, hasAM := readAttachedMedia(curItem.Metadata); !hasAM || am.DurationS == nil || *am.DurationS <= 0 {
			durS = plan.durS
		}
		return r.UpdateItemMeta(ctx, curItem.ID, store.ItemMeta{
			DurationS: durS,
			Metadata:  metaJSON,
		})
	}
	return nil
}

// retimeCues 對所有字幕句套用常數位移（下限為 0）與可選的靜音邊界吸附（±500ms），維持單調遞增且不讓相鄰句子產生新重疊。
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
					if in[i].StartMS >= in[i-1].EndMS && out[i-1].EndMS > minAllowed {
						minAllowed = out[i-1].EndMS
					}
				}
				if target >= minAllowed {
					newStart = target
					snappedStart = true
				}
			}
			if target, ok := nearestSilenceBoundary(silences, origEnd, false, silenceSnapWindowMS); ok {
				allowed := true
				if i+1 < len(in) && in[i].EndMS <= in[i+1].StartMS {
					// 原本不重疊的相鄰句子：吸附後的結尾不可超過下一句位移後的起點。
					nextStart := max(0, in[i+1].StartMS+offsetMS)
					if origEnd > nextStart {
						nextStart = origEnd
					}
					if target > nextStart {
						allowed = false
					}
				}
				if allowed {
					newEnd = target
					snappedEnd = true
				}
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

// sanitizeMediaName 清理關聯媒體上傳檔名，移除路徑分隔符與控制字元並依 UTF-8 rune 邊界保留安全副檔名。
func sanitizeMediaName(name string) string {
	stem, ext := splitSafeMediaName(name)
	return truncateUTF8Bytes(stem, MaxUploadNameBytes-len(ext), "media") + ext
}

func splitSafeMediaName(name string) (stem, ext string) {
	ext = strings.ToLower(filepath.Ext(name))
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
	rawStem := strings.TrimSuffix(name, filepath.Ext(name))
	if ext == "" && filepath.Ext(name) != "" {
		rawStem = name
	}
	var b strings.Builder
	for _, r := range rawStem {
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
	return cleanStem, ext
}

func truncateUTF8Bytes(s string, maxBytes int, fallback string) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for i, r := range s {
		rl := utf8.RuneLen(r)
		if n+rl > maxBytes {
			if i == 0 {
				return fallback[:min(len(fallback), maxBytes)]
			}
			return s[:i]
		}
		n += rl
	}
	return s
}

// reserveAndSaveUpload 在 dir 內以排他方式建立不撞名（UTF-8 與 255-byte 安全）的目標檔並搬移暫存檔（權限 0600）。
func reserveAndSaveUpload(dir, rawName, tmpPath string) (name, destPath string, err error) {
	stem, ext := splitSafeMediaName(rawName)
	const maxTries = 10000
	for n := 1; n <= maxTries; n++ {
		suffix := ""
		if n > 1 {
			suffix = fmt.Sprintf("-%d", n)
		}
		maxStem := MaxUploadNameBytes - len(ext) - len(suffix)
		candStem := truncateUTF8Bytes(stem, maxStem, "media")
		cand := candStem + suffix + ext
		candPath := filepath.Join(dir, cand)

		// 先嘗試 hard link（原子且避免 EEXIST 覆寫），失敗於非存在錯誤時再以 O_CREATE|O_EXCL 複製。
		if lerr := os.Link(tmpPath, candPath); lerr == nil {
			if cerr := os.Chmod(candPath, 0o600); cerr != nil {
				_ = os.Remove(candPath)
				return "", "", cerr
			}
			_ = os.Remove(tmpPath)
			return cand, candPath, nil
		} else if errors.Is(lerr, os.ErrExist) {
			continue
		}

		copied, cerr := copyFileExclusive(tmpPath, candPath)
		if errors.Is(cerr, os.ErrExist) {
			continue
		}
		if cerr != nil {
			return "", "", cerr
		}
		_ = copied
		_ = os.Remove(tmpPath)
		return cand, candPath, nil
	}
	return "", "", errors.New("upload: 找不到可用的不重複檔名")
}

func copyFileExclusive(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return 0, err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(dst)
		return 0, err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return 0, err
	}
	return n, nil
}
