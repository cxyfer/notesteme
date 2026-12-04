package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/cxyfer/notesteme/internal/langdetect"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/transcript"
)

// IsSubtitleExt 回報檔名或路徑的副檔名是否為支援的純字幕檔（.srt、.vtt、.ass、.ssa）。
func IsSubtitleExt(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".srt", ".vtt", ".ass", ".ssa":
		return true
	}
	return false
}

// platformForFile 依檔名副檔名分流：字幕檔歸為 PlatformSubtitle，其餘歸為 PlatformLocal。
func platformForFile(name string) string {
	if IsSubtitleExt(name) {
		return source.PlatformSubtitle
	}
	return source.PlatformLocal
}

// isFilePlatform 回報平台是否為本機檔案類型（local 或 subtitle）：共用本地路徑防護、雜湊去重與無頻道語意。
func isFilePlatform(platform string) bool {
	return platform == source.PlatformLocal || platform == source.PlatformSubtitle
}

// StripSubtitleStem 從字幕檔名去掉副檔名與尾端語言碼（例如 movie.en.srt → title="movie", lang="en"）。
// 尾段非有效語言碼（如 movie.raw.srt）時保留完整檔名、lang 回傳空字串。
func StripSubtitleStem(base string) (title, lang string) {
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	idx := strings.LastIndex(stem, ".")
	if idx <= 0 {
		return stem, ""
	}
	cand := stem[idx+1:]
	if !sidecarLang.MatchString(cand) {
		return stem, ""
	}
	parts := strings.Split(strings.ReplaceAll(cand, "_", "-"), "-")
	primary := strings.ToLower(parts[0])
	if len(primary) == 3 && media.BCP47(primary) == "" {
		return stem, ""
	}
	canon := media.CanonicalLang(cand)
	if canon == "" {
		return stem, ""
	}
	return stem[:idx], canon
}

// IsWellSegmentedSubtitles 依字幕結構特徵判斷是否為精調人工字幕：
//   - 若多數相鄰句重疊且出現滾動重複文字（常見自動字幕）→ false（進入 segment）。
//   - 若超過半數為極短碎詞（<= 4 個非空白字元且 <= 2 個單詞）→ false（進入 segment）。
//   - 若超過半數為無句末標點的長段（>= 80 字元或 >= 15 個單詞）→ false（進入 segment）。
//   - 其餘視為精調人工字幕 → true（kind=manual，預設略過 segment）。
func IsWellSegmentedSubtitles(cues []subtitle.Cue) bool {
	n := len(cues)
	if n == 0 {
		return true
	}
	var (
		rollingPairs int
		microCues    int
		longNoPunct  int
	)
	for i, c := range cues {
		text := strings.TrimSpace(c.Text)
		runes := nonSpaceRunes(text)
		words := len(strings.Fields(text))
		if runes <= 4 && words <= 2 {
			microCues++
		}
		if (runes >= 80 || words >= 15) && !hasSentencePunct(text) {
			longNoPunct++
		}
		if i > 0 {
			prev := cues[i-1]
			prevText := strings.TrimSpace(prev.Text)
			if c.StartMS < prev.EndMS && prevText != "" && text != "" {
				if strings.HasPrefix(text, prevText) || strings.HasSuffix(prevText, text) || strings.Contains(text, prevText) {
					rollingPairs++
				}
			}
		}
	}
	if n >= 4 && rollingPairs*3 >= n-1 {
		return false
	}
	if n >= 4 && microCues*2 > n {
		return false
	}
	if n >= 3 && longNoPunct*2 > n {
		return false
	}
	return true
}

func nonSpaceRunes(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

func hasSentencePunct(s string) bool {
	return strings.ContainsAny(s, ".?!。？！…")
}

// detectSubtitleLang 從字幕內容偵測語言（SRC-R11 第三層），中文帶字形（zh-Hant / zh-Hans）。
func detectSubtitleLang(cues []subtitle.Cue) (lang string, mixed bool) {
	var b strings.Builder
	for _, c := range cues {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(c.Text)
		if b.Len() >= 32<<10 {
			break
		}
	}
	det, ok := langdetect.Detect(b.String())
	if !ok || det.Lang == "" {
		return "", false
	}
	out := det.Lang
	if out == "zh" && det.Script != "" {
		out = "zh-" + det.Script
	}
	return transcript.NormalizeLang(out), det.Mixed
}

// subtitleAdapter 是純字幕檔（PlatformSubtitle）的平台實作：完全不呼叫 ffprobe / ffmpeg，
// 透過 pathguard 讀取並以 subtitle.ParseImport 驗證解析。
type subtitleAdapter struct {
	files   *pathguard.Guard
	media   *media.Tool
	dataDir string
}

func (a subtitleAdapter) open(sourcePath, externalID string) (string, []byte, *localStat, string, error) {
	la := localAdapter{files: a.files, dataDir: a.dataDir}
	f, abs, err := la.open(sourcePath, externalID)
	if err != nil {
		return "", nil, nil, "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", nil, nil, "", err
	}
	st := &localStat{Size: fi.Size(), MtimeNS: fi.ModTime().UnixNano()}
	data, err := readLimited(f)
	if err != nil {
		return "", nil, nil, "", err
	}
	sum := sha256.Sum256(data)
	return abs, data, st, hex.EncodeToString(sum[:]), nil
}

func (a subtitleAdapter) probe(ctx context.Context, it store.Item) (*probed, error) {
	abs, data, st, sha, err := a.open(it.SourcePath, it.ExternalID)
	if err != nil {
		return nil, err
	}
	cues, _, err := subtitle.ParseImport(data, subtitle.ImportFormatFromName(abs))
	if err != nil {
		return nil, localError(fmt.Sprintf("字幕檔無法解析：%v", err), err)
	}
	title, lang := StripSubtitleStem(filepath.Base(abs))
	langSource := ""
	if it.OriginalLang != "" {
		lang = it.OriginalLang
		langSource = it.LangSource
	} else if lang != "" {
		langSource = "metadata"
	} else if detLang, _ := detectSubtitleLang(cues); detLang != "" {
		lang = detLang
		langSource = "detected"
	}

	durCues := cues
	if (it.ContentSHA256 == "" || it.ContentSHA256 == sha) && len(readRetimeOps(it.Metadata)) > 0 {
		durCues = replayRetimeOps(ctx, a.files, a.media, a.dataDir, it, cues, readRetimeOps(it.Metadata))
	}
	var maxEnd int64
	for _, c := range durCues {
		if c.EndMS > maxEnd {
			maxEnd = c.EndMS
		}
	}
	var durS *int
	if maxEnd > 0 {
		d := int(math.Round(float64(maxEnd) / 1000))
		if d < 1 {
			d = 1
		}
		durS = &d
	}

	kind := transcript.KindManual
	if !IsWellSegmentedSubtitles(cues) {
		kind = transcript.KindAuto
	}
	out := &probed{
		Title:         title,
		DurationS:     durS,
		Language:      lang,
		LangSource:    langSource,
		MediaKind:     "subtitle",
		ContentSHA256: sha,
		Tracks:        []transcript.Track{{Lang: lang, Kind: kind, Handle: abs}},
	}
	if it.Origin != store.OriginUpload {
		out.LocalStat = st
	}
	if it.ContentSHA256 == "" || it.ContentSHA256 != sha {
		out.ComputedSHA256 = sha
	}
	return out, nil
}

func (a subtitleAdapter) fetchCues(ctx context.Context, it store.Item, _ transcript.Track, _ string) ([]subtitle.Cue, error) {
	abs, data, _, sha, err := a.open(it.SourcePath, it.ExternalID)
	if err != nil {
		return nil, err
	}
	cues, _, err := subtitle.ParseImport(data, subtitle.ImportFormatFromName(abs))
	if err != nil {
		return nil, errPermanent(fmt.Sprintf("字幕檔無法解析：%v", err))
	}
	if (it.ContentSHA256 == "" || it.ContentSHA256 == sha) && len(readRetimeOps(it.Metadata)) > 0 {
		cues = replayRetimeOps(ctx, a.files, a.media, a.dataDir, it, cues, readRetimeOps(it.Metadata))
	}
	return cues, nil
}

func (a subtitleAdapter) toolVersions(_ context.Context) (map[string]string, error) {
	return map[string]string{}, nil
}
