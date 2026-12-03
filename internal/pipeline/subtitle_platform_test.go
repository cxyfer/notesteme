package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/transcript"
)

func TestStripSubtitleStem(t *testing.T) {
	tests := []struct {
		base      string
		wantTitle string
		wantLang  string
	}{
		{"movie.en.srt", "movie", "en"},
		{"lecture.zh-Hant-TW.vtt", "lecture", "zh-Hant-TW"},
		{"talk.eng.ass", "talk", "en"},
		{"episode.1080p.srt", "episode.1080p", ""},
		{"clip.raw.srt", "clip.raw", ""},
		{"plain.srt", "plain", ""},
	}
	for _, tt := range tests {
		title, lang := StripSubtitleStem(tt.base)
		if title != tt.wantTitle || lang != tt.wantLang {
			t.Errorf("StripSubtitleStem(%q) = (%q, %q)，預期 (%q, %q)", tt.base, title, lang, tt.wantTitle, tt.wantLang)
		}
	}
}

func TestIsWellSegmentedSubtitles(t *testing.T) {
	well := []subtitle.Cue{
		{Index: 1, StartMS: 0, EndMS: 2500, Text: "Hello everyone, welcome to the talk."},
		{Index: 2, StartMS: 2600, EndMS: 5200, Text: "Today we will discuss distributed systems."},
		{Index: 3, StartMS: 5300, EndMS: 8000, Text: "Let us start with consensus algorithms."},
		{Index: 4, StartMS: 8100, EndMS: 10500, Text: "Thanks for listening."},
	}
	if !IsWellSegmentedSubtitles(well) {
		t.Error("精調人工字幕應判為 well-segmented")
	}

	micro := []subtitle.Cue{
		{Index: 1, StartMS: 0, EndMS: 300, Text: "Hi"},
		{Index: 2, StartMS: 300, EndMS: 600, Text: "all"},
		{Index: 3, StartMS: 600, EndMS: 900, Text: "we"},
		{Index: 4, StartMS: 900, EndMS: 1200, Text: "go"},
	}
	if IsWellSegmentedSubtitles(micro) {
		t.Error("碎詞字幕應判為需要斷句")
	}

	rolling := []subtitle.Cue{
		{Index: 1, StartMS: 0, EndMS: 2000, Text: "hello world"},
		{Index: 2, StartMS: 1000, EndMS: 3000, Text: "hello world welcome"},
		{Index: 3, StartMS: 2000, EndMS: 4000, Text: "hello world welcome to"},
		{Index: 4, StartMS: 3000, EndMS: 5000, Text: "hello world welcome to the show"},
	}
	if IsWellSegmentedSubtitles(rolling) {
		t.Error("滾動重疊字幕應判為需要斷句")
	}
}

func TestSubtitlePlatformPathIngestEndToEndWithoutFFprobe(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 不提供 Media（ffprobe/ffmpeg == nil），確認純字幕流程完全不依賴 ffprobe。
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	r.p.media = nil

	srt := "1\n00:00:01,000 --> 00:00:03,500\nHello everyone, welcome to this presentation.\n\n2\n00:00:04,000 --> 00:00:07,000\nWe are going to explore subtitle translation workflows.\n"
	subPath := filepath.Join(mediaDir, "keynote.en.srt")
	if err := os.WriteFile(subPath, []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{
		Overrides: map[string]any{
			"stages": map[string]any{
				"sponsorblock": map[string]any{"enabled": true},
				"frames":       map[string]any{"executor": "rules"},
				"segment":      map[string]any{"executor": "api", "provider": "anthropic", "model": "m"},
			},
			"outputs": []any{
				map[string]any{"target": "sidecar", "formats": []any{"srt"}},
			},
		},
	})
	if err != nil {
		t.Fatalf("IngestPath：%v", err)
	}
	if res.Item.Platform != source.PlatformSubtitle {
		t.Fatalf("platform = %q，預期 subtitle", res.Item.Platform)
	}
	if got := source.Ref(res.Item.Platform, res.Item.ExternalID, res.Item.Part); !strings.HasPrefix(got, "sub:") {
		t.Errorf("Ref = %q，預期 sub: 前綴", got)
	}

	r.run()

	det, err := r.p.Item(ctx, res.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if det.Item.Title != "keynote" || det.Item.OriginalLang != "en" || det.Item.MediaKind != "subtitle" {
		t.Errorf("metadata = title=%q lang=%q kind=%q", det.Item.Title, det.Item.OriginalLang, det.Item.MediaKind)
	}
	if det.Item.DurationS == nil || *det.Item.DurationS != 7 {
		t.Errorf("duration = %v，預期 7", det.Item.DurationS)
	}

	// 驗證各步驟狀態：metadata/transcript/normalize done；精調字幕跳過 segment（manual_captions）；sponsorblock/frames 短路略過；publish 完成。
	stages := map[string]store.StageRun{}
	for _, s := range det.Stages {
		stages[s.Stage] = s
	}
	for _, name := range []string{StageMetadata, StageTranscript, StageNormalize, StagePublish} {
		if stages[name].Status != store.StatusDone {
			t.Errorf("%s = %+v，預期 done", name, stages[name])
		}
	}
	if stages[StageSegment].Status != store.StatusSkipped || stages[StageSegment].BlockReason != SkipManualCaptions {
		t.Errorf("segment = %+v，預期 skipped(manual_captions)", stages[StageSegment])
	}
	if stages[StageSponsorBlock].Status != store.StatusSkipped || stages[StageSponsorBlock].BlockReason != SkipNotApplicable {
		t.Errorf("sponsorblock = %+v，預期 skipped(not_applicable)", stages[StageSponsorBlock])
	}
	if stages[StageFrames].Status != store.StatusSkipped || stages[StageFrames].BlockReason != SkipAudioOnly {
		t.Errorf("frames = %+v，預期 skipped(audio_only)", stages[StageFrames])
	}

	// 驗證來源紀錄為 subtitle-file。
	if len(det.Sources) == 0 || det.Sources[0].SourceID != transcript.SourceSubtitleFile {
		t.Errorf("sources = %+v，預期 subtitle-file", det.Sources)
	}

	// 驗證 /media 拒絕串流純字幕檔，previewVideo 短路回空字串。
	if _, _, _, err := r.p.MediaFile(ctx, res.Item.ID); !errors.Is(err, ErrNoMedia) {
		t.Errorf("MediaFile = %v，預期 ErrNoMedia", err)
	}
	if got := r.p.previewVideo(ctx, det.Item); got != "" {
		t.Errorf("previewVideo = %q，預期空字串", got)
	}

	// 驗證 sidecar 輸出不會覆寫原檔 keynote.en.srt，且不疊加語言碼。
	origData, err := os.ReadFile(subPath)
	if err != nil || string(origData) != srt {
		t.Errorf("原字幕檔不應被覆寫：%v %q", err, string(origData))
	}
	processedPath := filepath.Join(mediaDir, "keynote.en.processed.srt")
	if _, err := os.Stat(processedPath); err != nil {
		t.Errorf("同語系 sidecar 應寫成 keynote.en.processed.srt：%v", err)
	}

	// 若有目標譯文（zh-Hant-TW）再輸出 sidecar，應寫成 keynote.zh-Hant-TW.srt（不疊成 keynote.en.zh-Hant-TW.srt）。
	seedVariant(t, r, det.Item, subtitle.VariantTranslated, "zh-Hant-TW", "大家好，歡迎來到這場演講。", "我們將探索字幕翻譯工作流。")
	if _, err := r.p.Rerun(ctx, res.Item.ID, RerunRequest{
		From: StagePublish,
		Overrides: map[string]any{
			"outputs": []any{
				map[string]any{"target": "sidecar", "formats": []any{"srt"}, "lang": []any{"zh-Hant-TW"}},
			},
		},
	}); err != nil {
		t.Fatal(err)
	}
	r.run()
	zhPath := filepath.Join(mediaDir, "keynote.zh-Hant-TW.srt")
	if _, err := os.Stat(zhPath); err != nil {
		t.Errorf("譯文 sidecar 應寫成 keynote.zh-Hant-TW.srt：%v", err)
	}
	if _, err := os.Stat(filepath.Join(mediaDir, "keynote.en.zh-Hant-TW.srt")); !os.IsNotExist(err) {
		t.Errorf("不應疊加原檔語言碼建立 keynote.en.zh-Hant-TW.srt")
	}
}

func TestSubtitlePlatformUploadWithoutFFprobeAndLangDetect(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	r.p.files = pathguard.New(nil).With(filepath.Join(r.dir, "uploads"))
	r.p.media = nil

	// 無檔名語言尾碼：應由 langdetect 自動偵測為 en。
	vtt := "WEBVTT\n\n00:00:01.000 --> 00:00:04.000\nThis is a great presentation about distributed systems and caching.\n\n00:00:04.500 --> 00:00:08.000\nWe will walk through the architecture and why it works so well.\n"
	tmp := filepath.Join(t.TempDir(), "upload.vtt")
	if err := os.WriteFile(tmp, []byte(vtt), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(vtt))
	out, err := r.p.IngestUpload(ctx, UploadRequest{
		Name:    "architecture.vtt",
		TmpPath: tmp,
		SHA256:  hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatalf("IngestUpload：%v", err)
	}
	if !out.Created || out.Item.Platform != source.PlatformSubtitle || out.Item.ExternalID != "architecture.vtt" {
		t.Fatalf("out = %+v", out)
	}
	r.run()

	det, err := r.p.Item(ctx, out.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if det.Item.OriginalLang != "en" || det.Item.LangSource != "detected" {
		t.Errorf("偵測語言 = %q (%q)，預期 en (detected)", det.Item.OriginalLang, det.Item.LangSource)
	}

	// 列表以 platform=subtitle 篩選應能查到。
	page, err := r.p.ListItems(ctx, ItemQuery{Platform: source.PlatformSubtitle})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != out.Item.ID {
		t.Errorf("ListItems(subtitle) = %+v, %v", page.Items, err)
	}
	tr, err := r.p.Cues(ctx, out.Item.ID, CuesQuery{ToMS: -1})
	if err != nil || !slices.Equal(cueTexts(tr), []string{
		"This is a great presentation about distributed systems and caching.",
		"We will walk through the architecture and why it works so well.",
	}) {
		t.Errorf("cues = %+v, %v", tr.Cues, err)
	}
}
