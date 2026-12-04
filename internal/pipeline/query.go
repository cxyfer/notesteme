package pipeline

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/cxyfer/notesteme/internal/langtag"
	"github.com/cxyfer/notesteme/internal/sponsorblock"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

// Items 列出影音（不含垃圾桶中的）。
func (p *Pipeline) Items(ctx context.Context) ([]store.Item, error) {
	return p.st.Read().ListItems(ctx)
}

// Detail 是影音的詳情：各步驟的狀態，以及最近一次 Probe 各來源的結果（SRC-R17）。
type Detail struct {
	Item store.Item
	// ChannelName 是頻道名稱（同列表的 ItemPage.ChannelNames）；沒有頻道或頻道還沒有名稱時是空字串。
	ChannelName string
	Stages      []store.StageRun
	Sources     []store.Probe
	// Attempts 是各步驟（以 stage run ID 為 key）最近一個任務已經嘗試的次數；還沒有任務的步驟不在其中。
	Attempts map[string]int
	// SponsorSegments 是現行的 SponsorBlock 片段（SPB-R4）；步驟沒有執行過（沒有產出）時是 nil，沒有片段時是空切片。
	SponsorSegments []sponsorblock.Segment
	// Chapters 是現行的章節（CHAP-R7）；chapters 步驟沒有產生過產出時是 nil。
	Chapters *Chapters
	// Batches 是等待 Batch API 結果的步驟（以 stage run ID 為 key）正在等的 batch（BATCH 的介面）。
	Batches map[string]*BatchView
	// Summary 是現行的摘要（DIG-R5）；沒有摘要產出時是 nil。
	Summary *Summary
	// Reprobe 是排定的重新 Probe（SRC-R18），沒有排程時是 nil；BetterSource 是發現的更好來源（SRC-R23），沒有時是 nil。
	Reprobe      *ReprobeView
	BetterSource *store.BetterSource
	// ImportedFrom 是最近一次從 bundle 匯入的來源（BND-R8、N7）；沒有從 bundle 匯入過時是 nil。
	ImportedFrom *store.BundleImport
	// HubOrigin 是現行的原始字幕從 Hub 取得時的來源（HSHR-R9 的 hub_origin）；現行的原始字幕不是來自 Hub 時是 nil。
	HubOrigin *HubOrigin
	// Running 是執行中（running）的步驟（以 stage run ID 為 key）的任務完成數與 provider（LIB-R24）；
	// 其他狀態的步驟不在其中。
	Running map[string]RunningStage
	// AttachedMedia 是純字幕項目事後關聯的影音媒體；沒有關聯時是 nil。
	AttachedMedia *AttachedMedia
}

// RunningStage 是執行中步驟的補充說明（LIB-R24）：任務完成數的算法同總覽的 progress（LIB-R21，不含取消的任務），
// Provider 是 stage run 設定快照中 stages.<stage>.provider（沒有時是空字串）。
type RunningStage struct {
	Done, Total int
	Provider    string
}

// HubOrigin 是來源紀錄的 hub_origin（HSHR-R9）。Uploader 是 Hub 上的顯示名稱，是不可信的文字。
type HubOrigin struct {
	URL       string
	VersionID string
	SHA256    string
	Uploader  string
}

// Item 回傳影音詳情；不存在時回傳 store.ErrNotFound，在垃圾桶中時回傳 *InTrashError（DEL-R1）。
func (p *Pipeline) Item(ctx context.Context, id string) (Detail, error) {
	r := p.st.Read()
	it, err := r.ItemByID(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	if it.DeletedAt != nil {
		return Detail{}, &InTrashError{ItemID: it.ID}
	}
	all, err := r.StageRunsByItem(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	// 重跑之後同一個步驟有多筆 stage run，詳情只列最新的一筆，依步驟順序。
	latest := latestRuns(all)
	var stages []store.StageRun
	attempts := map[string]int{}
	var batches map[string]*BatchView
	var running map[string]RunningStage
	for _, s := range Stages {
		run, ok := latest[s]
		if !ok {
			continue
		}
		stages = append(stages, run)
		bv, err := waitingBatch(ctx, r, run)
		if err != nil {
			return Detail{}, err
		}
		if bv != nil {
			if batches == nil {
				batches = map[string]*BatchView{}
			}
			batches[run.ID] = bv
		}
		switch t, err := r.TaskByStageRun(ctx, run.ID); {
		case err == nil:
			attempts[run.ID] = t.Attempts
		case !errors.Is(err, store.ErrNotFound):
			return Detail{}, err
		}
		if run.Status == store.StatusRunning {
			rs, err := runningStage(ctx, r, run)
			if err != nil {
				return Detail{}, err
			}
			if running == nil {
				running = map[string]RunningStage{}
			}
			running[run.ID] = rs
		}
	}
	probes, err := r.LatestProbes(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	d := Detail{Item: it, Stages: stages, Sources: probes, Attempts: attempts, Batches: batches, Running: running}
	// 頻道名稱：和列表同一套規則（沒有名稱的頻道視為沒有）
	names, err := channelNames(ctx, r, []store.Item{it})
	if err != nil {
		return Detail{}, err
	}
	d.ChannelName = names[it.ChannelID]
	if d.Reprobe, d.BetterSource, err = reprobeDetail(ctx, r, id); err != nil {
		return Detail{}, err
	}
	switch b, ok, err := r.LatestBundleImport(ctx, id); {
	case err != nil:
		return Detail{}, err
	case ok:
		d.ImportedFrom = &b
	}
	if d.HubOrigin, err = currentHubOrigin(ctx, r, id); err != nil {
		return Detail{}, err
	}
	// 產出檔讀不到時只略過這個欄位，不讓整個詳情失敗。
	switch segs, ok, err := p.SponsorSegments(ctx, id); {
	case err != nil:
		p.log.WarnContext(ctx, "讀取 SponsorBlock 片段失敗", "item", id, "error", err)
	case ok:
		d.SponsorSegments = segs
	}
	switch ch, ok, err := p.ItemChapters(ctx, id); {
	case err != nil:
		p.log.WarnContext(ctx, "讀取章節失敗", "item", id, "error", err)
	case ok:
		d.Chapters = &ch
	}
	switch sm, ok, err := p.ItemSummary(ctx, id); {
	case err != nil:
		p.log.WarnContext(ctx, "讀取摘要失敗", "item", id, "error", err)
	case ok:
		d.Summary = &sm
	}
	if am, ok := readAttachedMedia(it.Metadata); ok {
		d.AttachedMedia = &am
	}
	return d, nil
}

// runningStage 算出執行中步驟的任務完成數與 provider（LIB-R24）。設定快照讀不到或格式不對時只略過 provider：
// 這只是列表上的補充說明，不讓整個詳情失敗。
func runningStage(ctx context.Context, r *store.Repo, run store.StageRun) (RunningStage, error) {
	done, total, err := r.StageRunTaskProgress(ctx, run.ID)
	if err != nil {
		return RunningStage{}, err
	}
	rs := RunningStage{Done: done, Total: total}
	if snap, err := r.Snapshot(ctx, run.ConfigSnapshotID); err == nil {
		if eff, err := ParseEffective(snap); err == nil {
			if cfg, err := eff.Stage(run.Stage); err == nil {
				rs.Provider = cfg.Provider
			}
		}
	}
	return rs, nil
}

// Runs 列出影音實際執行過的步驟與當時的生效設定，由新到舊（PIPE-R13）；
// 影音不存在時回傳 store.ErrNotFound，在垃圾桶中時回傳 *InTrashError（DEL-R1）。
func (p *Pipeline) Runs(ctx context.Context, id string) ([]store.ExecutedRun, error) {
	r := p.st.Read()
	it, err := r.ItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if it.DeletedAt != nil {
		return nil, &InTrashError{ItemID: it.ID}
	}
	return r.ExecutedRunsByItem(ctx, id)
}

// StageConfig 回傳影音某個步驟最新一筆 stage run 綁定的快照：config 是生效設定，layers 是組成它的各層
// （PRF-R2；M1 的舊快照是 {}）。只給驗收測試的 harness 使用（透過 app.Server.StageConfig），沒有 API 端點。
//
// 影音或步驟不存在時回傳 store.ErrNotFound。
func (p *Pipeline) StageConfig(ctx context.Context, itemID, stage string) (config, layers json.RawMessage, err error) {
	r := p.st.Read()
	if _, err := r.ItemByID(ctx, itemID); err != nil {
		return nil, nil, err
	}
	runs, err := r.StageRunsByItem(ctx, itemID)
	if err != nil {
		return nil, nil, err
	}
	run, ok := latestRuns(runs)[stage]
	if !ok {
		return nil, nil, store.ErrNotFound
	}
	cfg, err := r.Snapshot(ctx, run.ConfigSnapshotID)
	if err != nil {
		return nil, nil, err
	}
	ls, err := r.SnapshotLayers(ctx, run.ConfigSnapshotID)
	if err != nil {
		return nil, nil, err
	}
	return json.RawMessage(cfg), json.RawMessage(ls), nil
}

// CuesQuery 是取得字幕內容的條件。
type CuesQuery struct {
	// Variant 為空時依 OUT-R2 選處理得最完整的變體。
	Variant string
	// Lang 為空時使用影音的原文語言，沒有符合的就用最近產生的。
	Lang string
	// FromMS、ToMS 限定時間範圍；ToMS 小於 0 代表沒有上限（OUT-R3）。
	FromMS int64
	ToMS   int64
}

// ErrNoTranscript 表示影音還沒有符合條件的字幕。
var ErrNoTranscript = errors.New("這部影音還沒有符合條件的字幕。")

// Cues 回傳字幕。找不到符合的產出時回傳 ErrNoTranscript。
func (p *Pipeline) Cues(ctx context.Context, itemID string, q CuesQuery) (subtitle.Transcript, error) {
	_, tr, err := p.CuesWithItem(ctx, itemID, q)
	return tr, err
}

// CuesWithItem 同 Cues，另外回傳影音（下載檔名要用標題）。影音在垃圾桶中時回傳 *InTrashError（DEL-R1）。
func (p *Pipeline) CuesWithItem(ctx context.Context, itemID string, q CuesQuery) (store.Item, subtitle.Transcript, error) {
	it, chosen, err := p.pickTranscript(ctx, itemID, q)
	if err != nil {
		return store.Item{}, subtitle.Transcript{}, err
	}
	tr, err := p.readTranscriptArtifact(ctx, chosen)
	if err != nil {
		return store.Item{}, subtitle.Transcript{}, err
	}
	tr.Cues = subtitle.FilterRange(tr.Cues, q.FromMS, q.ToMS)
	return it, tr, nil
}

// CuesStream 是一份可以逐句讀取的字幕（NFR-RES-3）：Header 有語言、變體與講者，Cues 不使用。
// 保留已開啟並驗證過的檔案描述子，避免串流讀取期間受舊檔清除影響；呼叫端應在使用完後呼叫 Close。
type CuesStream struct {
	Header subtitle.Transcript
	path   string
	artSHA string
	f      *os.File
	q      CuesQuery
}

// Close 關閉 CuesStream 持有的檔案描述子（可重複呼叫）。
func (s *CuesStream) Close() error {
	if s == nil || s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f = nil
	return err
}

// Each 依序把時間範圍內的每一句交給 fn（OUT-R3 的範圍規則與 FilterRange 相同）；fn 回傳錯誤時停止。
// 產出檔是不可變的（新版本寫成新的檔案），sha256 已在開啟時驗證過。
func (s *CuesStream) Each(fn func(subtitle.Cue) error) error {
	c, err := s.cursor()
	if err != nil {
		return err
	}
	defer c.close()
	for {
		cue, ok, err := c.next()
		if err != nil || !ok {
			return err
		}
		if err := fn(cue); err != nil {
			return err
		}
	}
}

// cuesCursor 逐句讀一份字幕，時間範圍外的句子略過。
type cuesCursor struct {
	f  *os.File
	cr *subtitle.CuesReader
	q  CuesQuery
}

func (s *CuesStream) cursor() (*cuesCursor, error) {
	if s.f != nil {
		if _, err := s.f.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		cr, err := subtitle.NewCuesReader(bufio.NewReaderSize(s.f, 32<<10))
		if err != nil {
			return nil, err
		}
		// f 由 CuesStream 持有（供 OpenRender 兩遍讀取並於 CuesStream.Close 時關閉）。
		return &cuesCursor{cr: cr, q: s.q}, nil
	}
	f, err := os.Open(s.path)
	if err != nil {
		return nil, err
	}
	cr, err := subtitle.NewCuesReader(bufio.NewReaderSize(f, 32<<10))
	if err != nil {
		f.Close()
		return nil, err
	}
	return &cuesCursor{f: f, cr: cr, q: s.q}, nil
}

func (c *cuesCursor) next() (subtitle.Cue, bool, error) {
	for {
		cue, ok, err := c.cr.Next()
		if err != nil || !ok {
			return subtitle.Cue{}, false, err
		}
		if cue.EndMS > c.q.FromMS && (c.q.ToMS < 0 || cue.StartMS < c.q.ToMS) {
			return cue, true, nil
		}
	}
}

func (c *cuesCursor) close() {
	if c.f != nil {
		_ = c.f.Close()
	}
}

// StreamCuesWithItem 同 CuesWithItem，但不把字幕整份讀進記憶體（單軌的字幕下載使用，NFR-RES-3）：
// 先以串流計算 sha256（損毀時與 CuesWithItem 一樣標記並重跑），再讀到 cues 陣列的開頭確認格式；
// 所以錯誤仍在開始輸出之前決定。字幕本身由回傳的 CuesStream 逐句讀取。
func (p *Pipeline) StreamCuesWithItem(ctx context.Context, itemID string, q CuesQuery) (store.Item, *CuesStream, error) {
	it, chosen, err := p.pickTranscript(ctx, itemID, q)
	if err != nil {
		return store.Item{}, nil, err
	}
	cs, err := p.openCuesStream(ctx, chosen, q)
	var de *streamDecodeError
	if errors.As(err, &de) {
		err = de.err
	}
	if err != nil {
		return store.Item{}, nil, err
	}
	return it, cs, nil
}

// streamDecodeError 是 openCuesStream 讀 cues JSON 的標頭時的錯誤（sha256 已經相符）。
type streamDecodeError struct{ err error }

func (e *streamDecodeError) Error() string { return e.err.Error() }
func (e *streamDecodeError) Unwrap() error { return e.err }

// openCuesStream 開啟檔案驗證 sha256（若路徑因並行 retime 輪替則改讀新版，否則標記損毀並重跑），讀出標頭並保留檔案描述子給 CuesStream。
func (p *Pipeline) openCuesStream(ctx context.Context, a store.Artifact, q CuesQuery) (*CuesStream, error) {
	for attempt := 0; attempt < 2; attempt++ {
		path := filepath.Join(p.dataDir, filepath.FromSlash(a.Path))
		f, err := os.Open(path)
		if err == nil {
			err = verifyOpenedSHA256(f, a.SHA256)
			if err == nil {
				if _, serr := f.Seek(0, io.SeekStart); serr != nil {
					_ = f.Close()
					return nil, serr
				}
				cr, rerr := subtitle.NewCuesReader(bufio.NewReaderSize(f, 4<<10))
				if rerr != nil {
					_ = f.Close()
					return nil, &streamDecodeError{rerr}
				}
				return &CuesStream{Header: cr.Header, path: path, artSHA: a.SHA256, f: f, q: q}, nil
			}
			_ = f.Close()
		}
		if errors.Is(err, ErrCorruptArtifact) || errors.Is(err, os.ErrNotExist) {
			if attempt == 0 {
				if cur, ok := p.refreshArtifactIfRotated(ctx, a); ok {
					a = cur
					continue
				}
			}
			return nil, p.handleCorrupt(ctx, a)
		}
		return nil, err
	}
	return nil, p.handleCorrupt(ctx, a)
}

func verifyOpenedSHA256(f *os.File, want string) error {
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != want {
		return ErrCorruptArtifact
	}
	return nil
}

// pickTranscript 依 q 選出要讀的字幕產出（OUT-R2 的變體順序、語言規則）。
func (p *Pipeline) pickTranscript(ctx context.Context, itemID string, q CuesQuery) (store.Item, store.Artifact, error) {
	it, _, chosen, err := p.snapshotAndPickTranscript(ctx, itemID, q)
	return it, chosen, err
}

// snapshotAndPickTranscript 在同一組 CurrentArtifacts 快照中取得 item、全部字幕產出與主要目標產出。
func (p *Pipeline) snapshotAndPickTranscript(ctx context.Context, itemID string, q CuesQuery) (store.Item, []store.Artifact, store.Artifact, error) {
	if q.Variant != "" && !subtitle.Variant(q.Variant).Valid() {
		return store.Item{}, nil, store.Artifact{}, invalidf("variant 必須是 source、normalized、segmented、corrected、translated、proofread 或 edited。")
	}
	r := p.st.Read()
	it, err := r.ItemByID(ctx, itemID)
	if err != nil {
		return store.Item{}, nil, store.Artifact{}, err
	}
	if it.DeletedAt != nil {
		return store.Item{}, nil, store.Artifact{}, &InTrashError{ItemID: it.ID}
	}
	allArts, err := r.CurrentArtifacts(ctx, itemID, "transcript")
	if err != nil {
		return store.Item{}, nil, store.Artifact{}, err
	}
	chosen, err := pickTranscriptFrom(it, allArts, q)
	if err != nil {
		return store.Item{}, nil, store.Artifact{}, err
	}
	return it, allArts, chosen, nil
}

func pickTranscriptFrom(it store.Item, arts []store.Artifact, q CuesQuery) (store.Artifact, error) {
	// 先依語言篩選，再選變體：沒指定變體時，用篩選後還有的變體中最完整的。
	if q.Lang != "" {
		arts = filterArtifacts(arts, func(a store.Artifact) bool { return sameLang(a.Lang, q.Lang) })
	}
	variant := subtitle.Variant(q.Variant)
	if variant == "" {
		var have []subtitle.Variant
		for _, a := range arts {
			have = append(have, subtitle.Variant(a.Variant))
		}
		v, ok := subtitle.PickVariant(have)
		if !ok {
			return store.Artifact{}, ErrNoTranscript
		}
		variant = v
	}
	arts = filterArtifacts(arts, func(a store.Artifact) bool { return a.Variant == string(variant) })
	if len(arts) == 0 {
		return store.Artifact{}, ErrNoTranscript
	}
	chosen := arts[len(arts)-1] // 最近產生的
	if q.Lang == "" && it.OriginalLang != "" {
		for _, a := range arts {
			if strings.EqualFold(a.Lang, it.OriginalLang) {
				chosen = a
			}
		}
	}
	return chosen, nil
}

func filterArtifacts(in []store.Artifact, keep func(store.Artifact) bool) []store.Artifact {
	var out []store.Artifact
	for _, a := range in {
		if keep(a) {
			out = append(out, a)
		}
	}
	return out
}

// sameLang 比較兩個語言標記：忽略大小寫，也接受底線與完整標記的等價拼法（zh_hant_tw 與 zh-Hant-TW）。
func sameLang(a, b string) bool {
	return strings.EqualFold(a, b) || langtag.Equal(a, b)
}
