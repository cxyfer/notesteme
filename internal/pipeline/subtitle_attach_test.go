package pipeline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/inbox/fakemedia"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/search"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/youtube"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

type attachSilenceRunner struct {
	probeKind string // "video" or "audio"
	durationS string
	silences  string // ffmpeg silencedetect stderr
}

func (a attachSilenceRunner) Run(_ context.Context, c toolexec.Cmd) (toolexec.Result, error) {
	if filepath.Base(c.Path) == "ffprobe" {
		if a.probeKind == "audio" {
			return toolexec.Result{Stdout: []byte(`{"streams":[{"index":0,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"` + a.durationS + `","format_name":"mov,mp4"}}`)}, nil
		}
		return toolexec.Result{Stdout: []byte(`{"streams":[{"index":0,"codec_type":"video","codec_name":"h264"},{"index":1,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"` + a.durationS + `","format_name":"mov,mp4"}}`)}, nil
	}
	return toolexec.Result{Stderr: []byte(a.silences)}, nil
}

func newAttachMediaTool(t *testing.T, r toolexec.Runner) *media.Tool {
	t.Helper()
	dir := t.TempDir()
	cfg := map[string]string{}
	for _, name := range []string{"ffmpeg", "ffprobe"} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfg[name] = p
	}
	return media.New(r, toolexec.Resolver{Config: cfg, Vars: map[string]string{}})
}

func TestAttachLocalMediaAndStreamAndFramesUnlock(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "media")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool, _ := fakemedia.New(t)
	r.p.media = tool
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))

	srt := "1\n00:00:01,000 --> 00:00:03,000\nHello world.\n\n2\n00:00:04,000 --> 00:00:06,000\nSecond line.\n"
	subPath := filepath.Join(mediaDir, "talk.en.srt")
	if err := os.WriteFile(subPath, []byte(srt), 0o644); err != nil {
		t.Fatal(err)
	}
	vidPath := filepath.Join(mediaDir, "talk.mp4")
	vidBody := "VIDEO-attached-content"
	if err := os.WriteFile(vidPath, []byte(vidBody), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	det, err := r.p.AttachLocalMedia(ctx, AttachLocalMediaRequest{ItemID: res.Item.ID, Path: vidPath})
	if err != nil {
		t.Fatalf("AttachLocalMedia：%v", err)
	}
	// 保持 PlatformSubtitle 與 sub:... 不變。
	if det.Item.Platform != source.PlatformSubtitle || !strings.HasPrefix(source.Ref(det.Item.Platform, det.Item.ExternalID, det.Item.Part), "sub:") {
		t.Fatalf("platform/ref 被改寫：%s %s", det.Item.Platform, det.Item.ExternalID)
	}
	if det.AttachedMedia == nil || det.AttachedMedia.Kind != AttachedKindLocal || !det.AttachedMedia.HasVideo || det.AttachedMedia.Path != vidPath {
		t.Fatalf("AttachedMedia = %+v", det.AttachedMedia)
	}
	if det.Item.DurationS == nil || *det.Item.DurationS != 60 {
		t.Errorf("DurationS = %v，預期 60", det.Item.DurationS)
	}

	// MediaFile & MediaETag 支援串流關聯的本機影片。
	f, fi, streamIt, err := r.p.MediaFile(ctx, res.Item.ID)
	if err != nil {
		t.Fatalf("MediaFile：%v", err)
	}
	defer f.Close()
	gotBytes, _ := io.ReadAll(f)
	if string(gotBytes) != vidBody || filepath.Ext(streamIt.SourcePath) != ".mp4" {
		t.Errorf("stream = %q ext=%q", gotBytes, filepath.Ext(streamIt.SourcePath))
	}
	sum := sha256.Sum256([]byte(vidBody))
	wantETag := `"` + hex.EncodeToString(sum[:]) + `"`
	if etag := MediaETag(streamIt, fi); etag != wantETag {
		t.Errorf("MediaETag = %q，預期 %q", etag, wantETag)
	}

	// StageContext.AudioOnly 依 attached_media.has_video 推導：影片應解鎖 frames（不再是 audio_only）。
	sc, err := r.p.planContext(ctx, r.st.Read(), det.Item, StageFrames)
	if err != nil {
		t.Fatal(err)
	}
	if sc.AudioOnly {
		t.Errorf("關聯影片後 AudioOnly 應為 false")
	}

	// 驗證 framesVideo 能找到關聯的本機影片，previewVideo 亦回傳該路徑（需要 fakemedia 對 VideoSize 非 0 才抽幀，這裡至少確認 framesVideo 回傳路徑）。
	fvPath, _, _, err := r.p.framesVideo(ctx, det.Item)
	if err != nil || fvPath != vidPath {
		t.Errorf("framesVideo = %q, %v，預期 %q", fvPath, err, vidPath)
	}

	// 若 rerun metadata 應保留 attached_media。
	if _, err := r.p.Rerun(ctx, res.Item.ID, RerunRequest{From: StageMetadata}); err != nil {
		t.Fatal(err)
	}
	r.run()
	afterMeta, err := r.p.Item(ctx, res.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterMeta.AttachedMedia == nil || afterMeta.AttachedMedia.Path != vidPath {
		t.Errorf("metadata 重跑後應保留 attached_media，得到 %+v", afterMeta.AttachedMedia)
	}
}

func TestAttachUploadMediaAndAudioOnlyFramesSkipped(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool, _ := fakemedia.New(t)
	r.p.media = tool
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))

	subPath := filepath.Join(mediaDir, "ep.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:03,000\nAudio episode.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	tmpAudio := filepath.Join(t.TempDir(), "raw.m4a")
	audioBody := "AUDIO-uploaded-podcast"
	if err := os.WriteFile(tmpAudio, []byte(audioBody), 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(audioBody))
	det, err := r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:  res.Item.ID,
		Name:    "../../evil<name>.m4a",
		TmpPath: tmpAudio,
		SHA256:  hex.EncodeToString(sum[:]),
	})
	if err == nil {
		t.Fatal("包含路徑分隔字元的檔名應被拒絕")
	}

	det, err = r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:  res.Item.ID,
		Name:    "episode:1.m4a",
		TmpPath: tmpAudio,
		SHA256:  hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatalf("AttachUploadMedia：%v", err)
	}
	if det.AttachedMedia == nil || det.AttachedMedia.Kind != AttachedKindUpload || det.AttachedMedia.HasVideo {
		t.Fatalf("AttachedMedia = %+v", det.AttachedMedia)
	}
	dest := filepath.Join(r.dir, filepath.FromSlash(det.AttachedMedia.Path))
	if !strings.HasPrefix(det.AttachedMedia.Path, "uploads/"+res.Item.ID+"/media/") {
		t.Errorf("Path = %q，應在 uploads/<id>/media/ 底下", det.AttachedMedia.Path)
	}
	fi, err := os.Stat(dest)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("上傳檔權限 = %v, %v，預期 0600", fi.Mode().Perm(), err)
	}

	// 純音訊時 AudioOnly 仍為 true。
	sc, err := r.p.planContext(ctx, r.st.Read(), det.Item, StageFrames)
	if err != nil || !sc.AudioOnly {
		t.Errorf("純音訊 AudioOnly = %v, %v，預期 true", sc.AudioOnly, err)
	}
	// silenceFinder 啟用並使用關聯音訊。
	sf := newSilenceFinder(r.p, det.Item, TimingSettings{SplitTimingAudio: SplitAudioAuto}, 10000)
	if !sf.enabled {
		t.Errorf("關聯音訊後 silenceFinder 應啟用")
	}
}

func TestAttachURLMedia(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	dur := 185
	r.yt.info = youtube.Info{ID: "abc123xxxxx", Title: "YT Video", DurationS: &dur, MaxVideoW: 1920, MaxVideoH: 1080}

	subPath := filepath.Join(mediaDir, "yt.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:03,000\nHello.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	det, err := r.p.AttachURLMedia(ctx, AttachURLMediaRequest{
		ItemID: res.Item.ID,
		URL:    "https://youtu.be/abc123xxxxx",
	})
	if err != nil {
		t.Fatalf("AttachURLMedia：%v", err)
	}
	if det.AttachedMedia == nil || det.AttachedMedia.Kind != AttachedKindYouTube || det.AttachedMedia.ExternalID != "abc123xxxxx" || !det.AttachedMedia.HasVideo {
		t.Fatalf("AttachedMedia = %+v", det.AttachedMedia)
	}
	if det.Item.DurationS == nil || *det.Item.DurationS != 185 {
		t.Errorf("DurationS = %v，預期 185", det.Item.DurationS)
	}
	// YouTube 沒有本機檔案可串流：MediaFile 仍回 ErrNoMedia。
	if _, _, _, err := r.p.MediaFile(ctx, res.Item.ID); !errors.Is(err, ErrNoMedia) {
		t.Errorf("MediaFile = %v，預期 ErrNoMedia", err)
	}
}

func TestRetimeSubtitlesAllVariantsAtomicAndSilenceAlign(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.media = newAttachMediaTool(t, attachSilenceRunner{
		probeKind: "audio",
		durationS: "30.0",
		// 靜音片段：[0.0, 1.8]（cue 1 起點 2000ms 向左吸附到 1800ms），[3.9, 4.5]（cue 1 終點 3800ms 向右吸附到 3900ms，cue 2 起點 4600ms 吸附到 4500ms）
		silences: "[silencedetect @ 0x1] silence_start: 0.0\n[silencedetect @ 0x1] silence_end: 1.8\n" +
			"[silencedetect @ 0x1] silence_start: 3.9\n[silencedetect @ 0x1] silence_end: 4.5\n",
	})
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))

	subPath := filepath.Join(mediaDir, "talk.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,800\nFirst line.\n\n2\n00:00:03,600 --> 00:00:05,000\nSecond line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	audioPath := filepath.Join(mediaDir, "talk.m4a")
	if err := os.WriteFile(audioPath, []byte("AUDIO-body"), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	it, err := r.p.st.Read().ItemByID(ctx, res.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 為所有其餘變體種下現行產出：segmented、corrected、translated、proofread。
	seedVariantCues := func(variant subtitle.Variant, lang string, text1, text2 string) store.Artifact {
		tr := subtitle.Transcript{
			Lang:    lang,
			Variant: variant,
			Cues: []subtitle.Cue{
				{Index: 1, StartMS: 1000, EndMS: 2800, Text: text1, Timing: subtitle.TimingSource},
				{Index: 2, StartMS: 3600, EndMS: 5000, Text: text2, Timing: subtitle.TimingSource},
			},
		}
		prov, _ := json.Marshal(map[string]any{"stage": string(variant), "executor": "api"})
		na, err := r.p.newCuesArtifact(it.ID, tr, nil, prov)
		if err != nil {
			t.Fatal(err)
		}
		var out store.Artifact
		if err := r.p.st.Tx(ctx, func(tx *store.Repo) error {
			var ierr error
			out, ierr = tx.InsertArtifact(ctx, *na)
			return ierr
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	seedVariantCues(subtitle.VariantSegmented, "en", "First line.", "Second line.")
	seedVariantCues(subtitle.VariantCorrected, "en", "First line!", "Second line!")
	seedVariantCues(subtitle.VariantTranslated, "zh-Hant-TW", "第一句。", "第二句。")
	seedVariantCues(subtitle.VariantProofread, "zh-Hant-TW", "第一句校對。", "第二句校對。")

	if _, err := r.p.AttachLocalMedia(ctx, AttachLocalMediaRequest{ItemID: it.ID, Path: audioPath}); err != nil {
		t.Fatal(err)
	}

	// 套用 +1000ms 位移 + 靜音對齊：
	// cue 1: [1000, 2800] -> +1000 = [2000, 3800] -> 靜音吸附：StartMS 2000->1800, EndMS 3800->3900
	// cue 2: [3600, 5000] -> +1000 = [4600, 6000] -> 靜音吸附：StartMS 4600->4500, EndMS 6000 (無靜音)
	offset := int64(1000)
	retimeRes, err := r.p.RetimeSubtitles(ctx, RetimeRequest{
		ItemID:       it.ID,
		OffsetMS:     &offset,
		AlignSilence: true,
	})
	if err != nil {
		t.Fatalf("RetimeSubtitles：%v", err)
	}
	if retimeRes.UpdatedCount != 6 {
		t.Errorf("UpdatedCount = %d，預期 6（source, normalized, segmented, corrected, translated, proofread）", retimeRes.UpdatedCount)
	}

	// 驗證所有 6 個變體都一致更新且可通過 sha256 驗證！
	arts, err := r.p.st.Read().CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil || len(arts) != 6 {
		t.Fatalf("CurrentArtifacts = %d, %v", len(arts), err)
	}
	for _, a := range arts {
		tr, err := r.p.readTranscriptArtifact(ctx, a)
		if err != nil {
			t.Fatalf("變體 %s 驗證失敗：%v", a.Variant, err)
		}
		if len(tr.Cues) != 2 {
			t.Fatalf("變體 %s cue 數 = %d", a.Variant, len(tr.Cues))
		}
		c1, c2 := tr.Cues[0], tr.Cues[1]
		if c1.StartMS != 1800 || c1.EndMS != 3900 || c1.Timing != subtitle.TimingSilence {
			t.Errorf("變體 %s cue 1 = [%d, %d] (%s)，預期 [1800, 3900] (silence)", a.Variant, c1.StartMS, c1.EndMS, c1.Timing)
		}
		if c2.StartMS != 4500 || c2.EndMS != 6000 || c2.Timing != subtitle.TimingSilence {
			t.Errorf("變體 %s cue 2 = [%d, %d] (%s)，預期 [4500, 6000] (silence)", a.Variant, c2.StartMS, c2.EndMS, c2.Timing)
		}
	}

	// 驗證負偏移歸零夾緊與單調遞增不反轉。
	neg := int64(-3000)
	if _, err := r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: it.ID, OffsetMS: &neg}); err != nil {
		t.Fatalf("負偏移：%v", err)
	}
	tr, err := r.p.Cues(ctx, it.ID, CuesQuery{Variant: string(subtitle.VariantProofread), Lang: "zh-Hant-TW", ToMS: -1})
	if err != nil {
		t.Fatal(err)
	}
	if tr.Cues[0].StartMS != 0 || tr.Cues[0].EndMS != 900 || tr.Cues[1].StartMS != 1500 || tr.Cues[1].EndMS != 3000 {
		t.Errorf("負偏移後 cues = %+v", tr.Cues)
	}

	// 驗證全文搜尋索引的 start_ms / end_ms 同步更新。
	hits, err := r.p.st.Read().Search(ctx, store.SearchQuery{Folded: search.Fold("校對"), Lang: "zh-Hant-TW", Limit: 10})
	if err != nil || len(hits.Hits) != 2 {
		t.Fatalf("Search = %+v, %v", hits, err)
	}
	if hits.Hits[0].StartMS != 0 || hits.Hits[0].EndMS != 900 {
		t.Errorf("搜尋索引時間未同步：%d..%d", hits.Hits[0].StartMS, hits.Hits[0].EndMS)
	}
	_ = slices.Sort[[]string]
}
