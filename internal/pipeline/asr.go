package pipeline

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/cxyfer/notesteme/internal/audio"
	"github.com/cxyfer/notesteme/internal/errclass"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/groq"
	"github.com/cxyfer/notesteme/internal/source/mistral"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

// maxExtraChunks 是切出的塊仍超過上限時，最多比原本多切幾塊（SRC-R12）。
const maxExtraChunks = 3

// asrPreprocess 是語音轉錄前處理的參數（ADR-0016），進快取鍵與來源紀錄：改動後舊的快取就不再命中。
// 編碼參數本身在 internal/media（argv 固定），這裡記錄會影響結果的值。
func asrPreprocess(maxFileBytes int64) map[string]any {
	return map[string]any{
		"codec": "opus", "bitrate_kbps": 32, "channels": 1, "sample_rate": 16000,
		"max_file_bytes": maxFileBytes, "chunk_safety": audio.Safety, "chunk_overlap_s": audio.Overlap, "cut_window_s": audio.CutWindow,
	}
}

func asrPreprocessWithDuration(maxFileBytes int64, maxDurationS float64) map[string]any {
	m := asrPreprocess(maxFileBytes)
	if maxDurationS > 0 {
		m["max_duration_s"] = maxDurationS
	}
	return m
}

// audioSource 取得 ASR 要轉錄的原始音訊（ADR-0016）：YouTube 用 yt-dlp 下載，本機影音直接用原檔，
// Podcast 用 metadata 下載的音檔（不在了就重新下載）。
type audioSource interface {
	// fetch 回傳音訊檔的絕對路徑，以及取得時用到的外部工具版本（寫進來源紀錄）。
	// dir 是這次轉錄專用的暫存目錄，由呼叫端清除。
	fetch(ctx context.Context, it store.Item, dir string) (path string, versions map[string]string, err error)
}

// audioSourceFor 回傳平台的音訊來源；平台還不支援（或依賴沒有設定）時為 nil。
func audioSourceFor(d Deps, platform string) audioSource {
	switch {
	case platform == source.PlatformYouTube && d.YouTube != nil:
		return youtubeAudio{d.YouTube}
	case platform == source.PlatformLocal && d.Files != nil:
		return localAudio{localAdapter{files: d.Files, media: d.Media, dataDir: d.DataDir}}
	case platform == source.PlatformPodcast && d.HTTP != nil:
		return podcastAudioSource{audioDownloader{http: d.HTTP, media: d.Media, dataDir: d.DataDir, version: d.Version, st: d.Store}}
	}
	return nil
}

// youtubeAudio 以 yt-dlp 下載影片的音訊。
type youtubeAudio struct{ yt YouTube }

func (a youtubeAudio) fetch(ctx context.Context, it store.Item, dir string) (string, map[string]string, error) {
	// 版本要在轉錄之前取得：轉錄要付費，轉錄成功之後不能再有會失敗的步驟（失敗重試會重複付費）。
	version, err := a.yt.Version(ctx)
	if err != nil {
		return "", nil, err
	}
	path, err := a.yt.DownloadAudio(ctx, it.ExternalID, dir)
	if err != nil {
		return "", nil, &downloadError{err}
	}
	return path, map[string]string{"yt-dlp": version}, nil
}

// localAudio 直接使用本機影音檔（經 Guard 檢查與解析）。
type localAudio struct{ a localAdapter }

func (l localAudio) fetch(_ context.Context, it store.Item, _ string) (string, map[string]string, error) {
	f, abs, err := l.a.open(it.SourcePath, it.ExternalID)
	if err != nil {
		return "", nil, err
	}
	_ = f.Close()
	return abs, nil, nil
}

// transcriber 是 transcribeASR 用到的轉錄服務（Groq 實作它）。
type transcriber interface {
	Transcribe(ctx context.Context, audioPath, langHint string, opts ...groq.Option) (*groq.Result, error)
	// MaxFileBytes 是單一音檔的大小上限。
	MaxFileBytes() int64
}

type asrResult struct {
	Lang      string
	Cues      []subtitle.Cue
	DurationS float64
}

type asrClient interface {
	transcribe(ctx context.Context, audioPath, langHint string, expectS float64) (*asrResult, error)
	maxFileBytes() int64
	maxDurationS() float64
}

type groqASR struct {
	tr   transcriber
	opts []groq.Option
}

func (g groqASR) maxFileBytes() int64   { return g.tr.MaxFileBytes() }
func (g groqASR) maxDurationS() float64 { return 0 }
func (g groqASR) transcribe(ctx context.Context, audioPath, langHint string, expectS float64) (*asrResult, error) {
	opts := slices.Clone(g.opts)
	if expectS > 0 {
		opts = append(opts, groq.WithExpectedDuration(expectS))
	}
	res, err := g.tr.Transcribe(ctx, audioPath, langHint, opts...)
	if err != nil {
		return nil, err
	}
	return &asrResult{Lang: res.Lang, Cues: res.Cues, DurationS: res.DurationS}, nil
}

type mistralASR struct {
	mc   Mistral
	opts []mistral.Option
}

func (m mistralASR) maxFileBytes() int64   { return m.mc.MaxFileBytes() }
func (m mistralASR) maxDurationS() float64 { return m.mc.MaxDurationS() }
func (m mistralASR) transcribe(ctx context.Context, audioPath, langHint string, expectS float64) (*asrResult, error) {
	opts := slices.Clone(m.opts)
	if expectS > 0 {
		opts = append(opts, mistral.WithExpectedDuration(expectS))
	}
	res, err := m.mc.Transcribe(ctx, audioPath, langHint, opts...)
	if err != nil {
		return nil, err
	}
	return &asrResult{Lang: res.Lang, Cues: res.Cues, DurationS: res.DurationS}, nil
}

// errChunkTooLarge 表示切出的塊仍超過單檔上限，要多切一塊重新規劃。
var errChunkTooLarge = errors.New("切出的音訊塊超過單檔上限")

// transcribeASR 是共用的語音轉錄流程（SRC-R12、ADR-0016）：
//  1. 把 in 前處理成單聲道 16 kHz 的 Opus（dir/prepared.ogg）。
//  2. 不超過 tr 的單檔上限就上傳一次。
//  3. 超過就切塊：以上限的 90% 估算塊數，在每個切點附近找靜音，每塊前後各多取 5 秒，
//     從原始檔重新編碼；有任一塊仍超過上限就多切一塊重新規劃（最多多切 maxExtraChunks 塊）。
//  4. 依序轉錄各塊（語言提示用 langHint，不明時用第一個回報語言的塊），再接回單一時間軸（audio.Stitch）。
//
// in 與 dir 必須是絕對路徑；dir 的內容由呼叫端清除。langHint 為空代表讓 Whisper 自行偵測。
// 切塊時不做語言不符的重試：整份轉錄結果的語言由呼叫端檢查。
func transcribeASR(ctx context.Context, m *media.Tool, tr transcriber, in, dir, langHint string, opts ...groq.Option) (*groq.Result, error) {
	res, err := transcribeASRClient(ctx, m, groqASR{tr: tr, opts: opts}, in, dir, langHint, 0)
	if err != nil {
		return nil, err
	}
	return &groq.Result{Lang: res.Lang, Cues: res.Cues, DurationS: res.DurationS}, nil
}

// transcribeASRClient 是各 HTTP ASR provider 共用的前處理與切塊轉錄流程（支援檔案大小與音訊長度上限）。
func transcribeASRClient(ctx context.Context, m *media.Tool, tr asrClient, in, dir, langHint string, expectS float64) (*asrResult, error) {
	if m == nil {
		return nil, &errclass.Error{Class: errclass.ClassNeedsAction, Source: "ffmpeg", Message: msgNoFFmpeg, Actions: []string{"安裝 ffmpeg"}}
	}
	prepared := filepath.Join(dir, "prepared.ogg")
	if err := m.PrepareASR(ctx, in, prepared); err != nil {
		return nil, err
	}
	fi, err := os.Stat(prepared)
	if err != nil {
		return nil, err
	}
	limit, maxDur := tr.maxFileBytes(), tr.maxDurationS()
	var (
		probed    bool
		durationS float64
	)
	if maxDur > 0 && fi.Size() <= limit {
		info, err := m.Probe(ctx, prepared)
		if err != nil {
			return nil, err
		}
		probed, durationS = true, info.DurationS
	}
	var res *asrResult
	if (limit > 0 && fi.Size() > limit) || (maxDur > 0 && durationS > maxDur) {
		res, err = transcribeChunksClient(ctx, m, tr, in, prepared, fi.Size(), limit, maxDur, probed, durationS, langHint)
	} else {
		res, err = tr.transcribe(ctx, prepared, langHint, expectS)
	}
	if err != nil {
		return nil, err
	}
	// SRC-R13：在接回單一時間軸之後才合併連續重複，切塊接縫兩側的重複也算。
	res.Cues = collapseRepeats(res.Cues)
	return res, nil
}

// minHallucinatedRun 是 SRC-R13 的「連續 N 次以上完全相同的句子只保留一次」的 N（預設值，依 M0 結果調整）。
const minHallucinatedRun = 3

// collapseRepeats 把連續 minHallucinatedRun 次以上文字完全相同（去掉前後空白後比較）的 cue 只留第一句，
// 時間維持第一句原本的時間；只重複兩次的保留，交錯出現（A B A B）不算連續。回傳的 cue 重新從 1 編號。
func collapseRepeats(cues []subtitle.Cue) []subtitle.Cue {
	out := make([]subtitle.Cue, 0, len(cues))
	for i := 0; i < len(cues); {
		j := i + 1
		text := strings.TrimSpace(cues[i].Text)
		for j < len(cues) && strings.TrimSpace(cues[j].Text) == text {
			j++
		}
		if j-i >= minHallucinatedRun {
			out = append(out, cues[i])
		} else {
			out = append(out, cues[i:j]...)
		}
		i = j
	}
	for k := range out {
		out[k].Index = k + 1
	}
	return out
}

// transcribeChunksClient 是 transcribeASRClient 的切塊路徑；size 或長度已確認超過上限。
func transcribeChunksClient(ctx context.Context, m *media.Tool, tr asrClient, in, prepared string, size, limit int64, maxDur float64, probed bool, d float64, langHint string) (*asrResult, error) {
	if !probed {
		info, err := m.Probe(ctx, prepared)
		if err != nil {
			return nil, err
		}
		d = info.DurationS
	}
	if d <= 0 {
		return nil, &errclass.Error{Class: errclass.ClassPermanent, Source: "ffprobe", Message: "無法取得音訊長度，無法切塊。"}
	}

	n := 2
	if limit > 0 && size > limit {
		n = max(n, audio.ChunkCount(size, limit, audio.Safety))
	}
	if maxDur > 0 && d > maxDur {
		n = max(n, int(math.Ceil(d/(maxDur*audio.Safety))))
	}
	var (
		chunks []audio.Chunk
		files  []string
		err    error
	)
	for extra := 0; ; extra++ {
		chunks, files, err = planChunks(ctx, m, in, prepared, d, n+extra, limit, maxDur)
		if err == nil {
			break
		}
		if !errors.Is(err, errChunkTooLarge) {
			return nil, err
		}
		if extra >= maxExtraChunks {
			return nil, &errclass.Error{
				Class: errclass.ClassPermanent, Source: "ffmpeg", Message: "音檔切塊後仍超過語音轉錄服務的大小上限。",
				Detail: fmt.Sprintf("切成 %d 塊後仍有塊超過 %d bytes", n+extra, limit), Err: err,
			}
		}
	}

	parts := make([][]subtitle.Cue, len(chunks))
	var lang string
	hint := langHint
	for i, f := range files {
		// 每一塊各自記帳，預留依這一塊的長度（COST-R5）。
		res, err := tr.transcribe(ctx, f, hint, chunks[i].EndS-chunks[i].StartS)
		_ = os.Remove(f) // 傳完就刪，減少暫存用量
		switch {
		case err == nil:
			parts[i] = res.Cues
			if lang == "" && res.Lang != "" {
				lang = res.Lang
				if hint == "" {
					hint = groq.LangHint(res.Lang)
				}
			}
		case errors.Is(err, errclass.ErrNoResult):
			// 這一塊沒有語音（例如靜音）；其他塊仍可能有。
		default:
			return nil, err
		}
	}
	cues := audio.Stitch(chunks, parts)
	if len(cues) == 0 {
		return nil, groq.ErrNoTranscript
	}
	return &asrResult{Lang: lang, Cues: cues, DurationS: d}, nil
}

// planChunks 規劃成 n 塊並切出檔案（prepared 同目錄下的 chunk-<i>.ogg）：
// 在每個切點（總長的 k/n）附近找靜音，再從原始檔 in 重新編碼各塊。有任一塊超過 limit 或 maxDur 時
// 刪除已切出的檔案並回傳 errChunkTooLarge。
func planChunks(ctx context.Context, m *media.Tool, in, prepared string, d float64, n int, limit int64, maxDur float64) ([]audio.Chunk, []string, error) {
	cuts := make([]float64, 0, n-1)
	for k := 1; k < n; k++ {
		target := d * float64(k) / float64(n)
		from := max(0, target-audio.CutWindow/2)
		sil, err := m.Silences(ctx, prepared, from, min(audio.CutWindow, d-from))
		if err != nil {
			return nil, nil, err
		}
		cuts = append(cuts, audio.PickCut(target, sil, audio.CutWindow))
	}
	chunks := audio.Chunks(d, cuts, audio.Overlap)
	dir := filepath.Dir(prepared)
	var files []string
	cleanup := func() {
		for _, f := range files {
			_ = os.Remove(f)
		}
	}
	for i, c := range chunks {
		out := filepath.Join(dir, fmt.Sprintf("chunk-%d.ogg", i))
		files = append(files, out)
		if err := m.ExtractASRChunk(ctx, in, out, c.StartS, c.EndS-c.StartS); err != nil {
			cleanup()
			return nil, nil, err
		}
		fi, err := os.Stat(out)
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		if (limit > 0 && fi.Size() > limit) || (maxDur > 0 && (c.EndS-c.StartS) > maxDur) {
			cleanup()
			return nil, nil, errChunkTooLarge
		}
	}
	return chunks, files, nil
}
