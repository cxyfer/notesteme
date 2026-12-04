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
	"unicode/utf8"

	"github.com/cxyfer/notesteme/internal/backup"
	"github.com/cxyfer/notesteme/internal/inbox/fakemedia"
	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/notes"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/search"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/source/bilibili"
	"github.com/cxyfer/notesteme/internal/source/youtube"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/toolexec"
	"github.com/cxyfer/notesteme/internal/transcript"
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
	if !strings.HasPrefix(det.AttachedMedia.Path, "uploads/"+res.Item.ID+"/") || strings.Count(det.AttachedMedia.Path, "/") != 2 {
		t.Errorf("Path = %q，應為兩層路徑 uploads/<id>/<name>", det.AttachedMedia.Path)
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

func TestAttachUploadBackupAndHoldUploads(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool, _ := fakemedia.New(t)
	r.p.media = tool
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))

	subPath := filepath.Join(mediaDir, "bk.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\nBackup line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	tmp1 := filepath.Join(t.TempDir(), "first.m4a")
	b1 := []byte("AUDIO-first-version")
	if err := os.WriteFile(tmp1, b1, 0o600); err != nil {
		t.Fatal(err)
	}
	s1 := sha256.Sum256(b1)
	d1, err := r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:  res.Item.ID,
		Name:    "talk.m4a",
		TmpPath: tmp1,
		SHA256:  hex.EncodeToString(s1[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	abs1 := filepath.Join(r.dir, filepath.FromSlash(d1.AttachedMedia.Path))

	// UploadFiles 與 SnapshotUploadFiles 都必須納入補掛的上傳檔，且路徑通過 backup.ParseUploadPath。
	ufs, err := r.p.st.Read().UploadFiles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ufs) != 1 || ufs[0].SourcePath != d1.AttachedMedia.Path || ufs[0].SHA256 != hex.EncodeToString(s1[:]) {
		t.Fatalf("UploadFiles = %+v，預期含 %s", ufs, d1.AttachedMedia.Path)
	}
	if id, _, ok := backup.ParseUploadPath(ufs[0].SourcePath); !ok || id != res.Item.ID {
		t.Errorf("ParseUploadPath(%q) = %v, %q", ufs[0].SourcePath, ok, id)
	}

	// 備份快照期間（HoldUploads）替換上傳檔：舊檔應延後到 release() 才刪除。
	release := r.p.HoldUploads()
	tmp2 := filepath.Join(t.TempDir(), "second.m4a")
	b2 := []byte("AUDIO-second-version")
	if err := os.WriteFile(tmp2, b2, 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := sha256.Sum256(b2)
	d2, err := r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:  res.Item.ID,
		Name:    "talk.m4a",
		TmpPath: tmp2,
		SHA256:  hex.EncodeToString(s2[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	if d2.AttachedMedia.Path == d1.AttachedMedia.Path {
		t.Errorf("重名上傳應配置新檔名：%q", d2.AttachedMedia.Path)
	}
	if _, err := os.Stat(abs1); err != nil {
		t.Errorf("HoldUploads 持有期間舊檔 %q 不應被刪除：%v", abs1, err)
	}
	release()
	if _, err := os.Stat(abs1); !os.IsNotExist(err) {
		t.Errorf("release() 後舊檔 %q 應被刪除，err=%v", abs1, err)
	}
}

func TestAttachAtomicRollbackOnRetimeError(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tool, _ := fakemedia.New(t)
	r.p.media = tool
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))

	subPath := filepath.Join(mediaDir, "rollback.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\nLine.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 注意：尚未跑完 r.run()，此時還沒有 transcript 產出！
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}

	tmp1 := filepath.Join(t.TempDir(), "ok.m4a")
	if err := os.WriteFile(tmp1, []byte("AUDIO-old-media"), 0o600); err != nil {
		t.Fatal(err)
	}
	d1, err := r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:  res.Item.ID,
		Name:    "old.m4a",
		TmpPath: tmp1,
	})
	if err != nil {
		t.Fatal(err)
	}
	abs1 := filepath.Join(r.dir, filepath.FromSlash(d1.AttachedMedia.Path))

	// 嘗試替換媒體並同時要求 offset_ms（因尚無 transcript 會回 ErrNoTranscript）：
	// 舊媒體關聯與舊檔都必須保持完好，且新上傳的檔案不得殘留。
	tmp2 := filepath.Join(t.TempDir(), "bad.m4a")
	if err := os.WriteFile(tmp2, []byte("AUDIO-new-failed"), 0o600); err != nil {
		t.Fatal(err)
	}
	offset := int64(500)
	_, err = r.p.AttachUploadMedia(ctx, AttachUploadMediaRequest{
		ItemID:   res.Item.ID,
		Name:     "new-failed.m4a",
		TmpPath:  tmp2,
		OffsetMS: &offset,
	})
	if !errors.Is(err, ErrNoTranscript) {
		t.Fatalf("預期 ErrNoTranscript，得到 %v", err)
	}
	if _, err := os.Stat(abs1); err != nil {
		t.Errorf("舊上傳檔 %q 應仍存在：%v", abs1, err)
	}
	after, err := r.p.Item(ctx, res.Item.ID)
	if err != nil || after.AttachedMedia == nil || after.AttachedMedia.Path != d1.AttachedMedia.Path {
		t.Errorf("失敗後舊關聯應完好，得到 %+v, %v", after.AttachedMedia, err)
	}
	ents, _ := os.ReadDir(filepath.Join(r.dir, "uploads", res.Item.ID))
	if len(ents) != 1 {
		t.Errorf("失敗後不該殘留新上傳檔，目錄共有 %d 個檔案", len(ents))
	}
}

func TestRetimeImmutablePathsNoteStaleAndActiveStage(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	subPath := filepath.Join(mediaDir, "note.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\nLine.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	artsBefore, err := r.p.st.Read().CurrentArtifacts(ctx, res.Item.ID, "transcript")
	if err != nil || len(artsBefore) == 0 {
		t.Fatalf("CurrentArtifacts = %d, %v", len(artsBefore), err)
	}
	var srcArt store.Artifact
	for _, a := range artsBefore {
		if a.Variant == string(subtitle.VariantNormalized) || a.Variant == string(subtitle.VariantSource) {
			srcArt = a
		}
	}
	oldPath := filepath.Join(r.dir, filepath.FromSlash(srcArt.Path))

	// 建立參照該字幕 sha256 的筆記產出，驗證重對齊前 Stale 為 false。
	noteID := store.NewID()
	doc := noteDoc{Lang: "en", Markdown: "# Note\n00:01 Line.", Checks: []notes.Check{}}
	noteBytes, _ := json.Marshal(doc)
	noteRel, noteSHA, noteSize, err := writeArtifactFile(r.dir, res.Item.ID, noteID, func(w io.Writer) error {
		_, werr := w.Write(noteBytes)
		return werr
	})
	if err != nil {
		t.Fatal(err)
	}
	noteProv, _ := json.Marshal(map[string]any{
		"stage":        StageNote,
		"derived_from": []map[string]string{{"artifact": srcArt.ID, "variant": srcArt.Variant, "sha256": srcArt.SHA256}},
	})
	if err := r.p.st.Tx(ctx, func(tx *store.Repo) error {
		_, err := tx.InsertArtifact(ctx, store.NewArtifact{
			ID: noteID, ItemID: res.Item.ID, Kind: KindNote, Variant: KindNote, Lang: "en", Format: noteFmt,
			Path: noteRel, SHA256: noteSHA, Size: noteSize, Parents: []string{srcArt.ID}, Provenance: noteProv,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	nvBefore, err := r.p.ItemNote(ctx, res.Item.ID, "")
	if err != nil || nvBefore.Stale {
		t.Fatalf("重對齊前 Stale = %v, %v", nvBefore.Stale, err)
	}

	// 重對齊後應換成新路徑、刪除舊檔，且筆記標示 Stale: true（NOTE-R10）。
	offset := int64(500)
	if _, err := r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: res.Item.ID, OffsetMS: &offset}); err != nil {
		t.Fatal(err)
	}
	artAfter, err := r.p.st.Read().Artifact(ctx, srcArt.ID)
	if err != nil {
		t.Fatal(err)
	}
	if artAfter.Path == srcArt.Path {
		t.Errorf("重對齊應寫入新的不可變檔案路徑，仍為 %q", artAfter.Path)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Errorf("舊產出檔 %q 應於交易提交後刪除，err=%v", oldPath, err)
	}
	nvAfter, err := r.p.ItemNote(ctx, res.Item.ID, "")
	if err != nil || !nvAfter.Stale {
		t.Errorf("重對齊後筆記應標示 Stale=true，得到 %v, %v", nvAfter.Stale, err)
	}

	// 有待處理／執行中的字幕步驟時，重對齊應被拒絕（409 retime_stage_active）。
	if _, err := r.p.Rerun(ctx, res.Item.ID, RerunRequest{From: StageNormalize}); err != nil {
		t.Fatal(err)
	}
	_, err = r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: res.Item.ID, OffsetMS: &offset})
	var ts *TaskStateError
	if !errors.As(err, &ts) || ts.Code != CodeRetimeStageActive {
		t.Errorf("執行中步驟應拒絕 retime，得到 %v", err)
	}
}

func TestRetimeSilenceNoOverlapUTF8NameAndBilibiliSkip(t *testing.T) {
	// 1. 靜音吸附不可讓原本不重疊的相鄰句子產生新重疊。
	in := []subtitle.Cue{
		{Index: 1, StartMS: 1900, EndMS: 1950, Text: "A"},
		{Index: 2, StartMS: 2000, EndMS: 2500, Text: "B"},
	}
	sil := []media.Silence{{StartS: 2.25, EndS: 3.0}}
	out := retimeCues(in, 0, true, sil)
	if out[0].EndMS > out[1].StartMS {
		t.Errorf("靜音吸附造成相鄰句子重疊：cue0=[%d,%d] cue1=[%d,%d]", out[0].StartMS, out[0].EndMS, out[1].StartMS, out[1].EndMS)
	}

	// 2. UTF-8 中文長檔名截斷必須維持合法 UTF-8 且連後綴不超過 255 bytes。
	longCJK := strings.Repeat("演講音訊", 40) + ".m4a" // 40*12 = 480 bytes
	clean := sanitizeMediaName(longCJK)
	if !utf8.ValidString(clean) || len(clean) > MaxUploadNameBytes {
		t.Errorf("sanitizeMediaName 不合法 UTF-8 或超長：len=%d valid=%v", len(clean), utf8.ValidString(clean))
	}
	dir := t.TempDir()
	for i := 0; i < 2; i++ {
		tmp := filepath.Join(t.TempDir(), "src.m4a")
		if err := os.WriteFile(tmp, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, _, err := reserveAndSaveUpload(dir, longCJK, tmp)
		if err != nil {
			t.Fatalf("reserveAndSaveUpload #%d：%v", i, err)
		}
		if !utf8.ValidString(got) || len(got) > MaxUploadNameBytes {
			t.Errorf("保留檔名 #%d 不合法 UTF-8 或超長：len=%d valid=%v", i, len(got), utf8.ValidString(got))
		}
	}

	// 3. 補掛 Bilibili 時，planContext 應標記 FramesUnsupported 並在 executor 略過 frames（not_applicable）。
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	r.p.bili = &fakeBili{info: bilibili.Info{ID: "BV1xx411c7mD", Title: "Bili"}}
	subPath := filepath.Join(mediaDir, "bili.zh.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\n嗨。\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()
	det, err := r.p.AttachURLMedia(ctx, AttachURLMediaRequest{
		ItemID: res.Item.ID,
		URL:    "https://www.bilibili.com/video/BV1xx411c7mD",
	})
	if err != nil {
		t.Fatal(err)
	}
	sc, err := r.p.planContext(ctx, r.st.Read(), det.Item, StageFrames)
	if err != nil {
		t.Fatal(err)
	}
	if !sc.FramesUnsupported {
		t.Fatalf("補掛 Bilibili 應設 FramesUnsupported=true")
	}
	eff, err := ParseEffective(`{"stages":{"frames":{"executor":"rules"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	sr, err := ResolveExecutor(eff, StageFrames, sc)
	if err != nil {
		t.Fatal(err)
	}
	if !sr.Skip || sr.Reason != SkipNotApplicable {
		t.Errorf("Bilibili 補掛時 frames 應 skipped(not_applicable)，得到 %+v", sr)
	}
}

func TestRetimeOpsReplayDurationChaptersAndFramesWithdraw(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	r.yt.info = youtube.Info{ID: "yt111111111", Title: "YT1"}

	subPath := filepath.Join(mediaDir, "replay.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\nOne.\n\n2\n00:00:03,000 --> 00:00:04,000\nTwo.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	// 未掛媒體時正位移 +5000ms，應同步更新 items.duration_s（4s -> 9s）並寫入 retime_ops。
	off1 := int64(5000)
	if _, err := r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: res.Item.ID, OffsetMS: &off1}); err != nil {
		t.Fatal(err)
	}
	itAfter1, err := r.p.st.Read().ItemByID(ctx, res.Item.ID)
	if err != nil {
		t.Fatal(err)
	}
	if itAfter1.DurationS == nil || *itAfter1.DurationS != 9 {
		t.Errorf("DurationS = %v，預期 9", itAfter1.DurationS)
	}
	if ops := readRetimeOps(itAfter1.Metadata); len(ops) != 1 || ops[0].OffsetMS != 5000 {
		t.Errorf("retime_ops = %+v，預期 1 筆 +5000ms", ops)
	}

	// 模擬備份還原重跑 metadata + subtitleAdapter.fetchCues：重播 retime_ops，source 仍保有位移後時間。
	if _, err := r.p.Rerun(ctx, res.Item.ID, RerunRequest{From: StageMetadata}); err != nil {
		t.Fatal(err)
	}
	r.run()
	ad, err := r.p.adapterFor(source.PlatformSubtitle)
	if err != nil {
		t.Fatal(err)
	}
	itAfterMeta, _ := r.p.st.Read().ItemByID(ctx, res.Item.ID)
	rebuiltCues, err := ad.fetchCues(ctx, itAfterMeta, transcript.Track{Lang: "en"}, "")
	if err != nil || len(rebuiltCues) != 2 || rebuiltCues[0].StartMS != 6000 {
		t.Fatalf("重播 retime_ops 後 cues = %+v, err=%v", rebuiltCues, err)
	}

	// 種下 LLM chapters（origin: llm, cue 1 / cue 2），再重對齊 +1000ms：章節 start_ms/end_ms 應同步更新。
	arts, err := r.p.st.Read().CurrentArtifacts(ctx, res.Item.ID, "transcript")
	if err != nil || len(arts) == 0 {
		t.Fatal(err)
	}
	chapDoc := Chapters{
		Origin: ChapterOriginLLM,
		Chapters: []Chapter{
			{Title: "Intro", StartMS: 0, EndMS: 8000, Cue: 1},
			{Title: "Main", StartMS: 8000, EndMS: 9000, Cue: 2},
		},
	}
	chapBody, _ := json.Marshal(chapDoc)
	chapArt, err := r.p.newChaptersArtifact(res.Item.ID, chapBody, []string{arts[0].ID}, json.RawMessage(`{"stage":"chapters"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.st.Tx(ctx, func(tx *store.Repo) error {
		_, err := tx.InsertArtifact(ctx, *chapArt)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	off2 := int64(1000)
	if _, err := r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: res.Item.ID, OffsetMS: &off2}); err != nil {
		t.Fatal(err)
	}
	syncedChap, ok, err := r.p.ItemChapters(ctx, res.Item.ID)
	if err != nil || !ok || len(syncedChap.Chapters) != 2 {
		t.Fatalf("ItemChapters = %+v, %v, %v", syncedChap, ok, err)
	}
	if syncedChap.Chapters[1].StartMS != 9000 || syncedChap.Chapters[0].EndMS != 9000 {
		t.Errorf("章節未隨 retime 同步：%#v", syncedChap.Chapters)
	}

	// 先掛 YouTube #1 並種下 frames 產出，再換掛 YouTube #2 時應撤下舊 frames。
	if _, err := r.p.AttachURLMedia(ctx, AttachURLMediaRequest{ItemID: res.Item.ID, URL: "https://youtu.be/yt111111111"}); err != nil {
		t.Fatal(err)
	}
	frameID := store.NewID()
	frameRel, frameSHA, frameSize, err := writeArtifactFile(r.dir, res.Item.ID, frameID, func(w io.Writer) error {
		_, e := w.Write([]byte(`{"candidates":[]}`))
		return e
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.p.st.Tx(ctx, func(tx *store.Repo) error {
		_, err := tx.InsertArtifact(ctx, store.NewArtifact{
			ID: frameID, ItemID: res.Item.ID, Kind: KindFrames, Variant: KindFrames, Format: framesFmt,
			Path: frameRel, SHA256: frameSHA, Size: frameSize, Provenance: json.RawMessage(`{"stage":"frames"}`),
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	r.yt.info = youtube.Info{ID: "yt222222222", Title: "YT2"}
	if _, err := r.p.AttachURLMedia(ctx, AttachURLMediaRequest{ItemID: res.Item.ID, URL: "https://youtu.be/yt222222222"}); err != nil {
		t.Fatal(err)
	}
	framesAfter, err := r.p.st.Read().CurrentArtifacts(ctx, res.Item.ID, KindFrames)
	if err != nil || len(framesAfter) != 0 {
		t.Errorf("更換媒體後舊 frames 應已撤下，剩餘 %d 筆, err=%v", len(framesAfter), err)
	}
}

func TestRotatedArtifactReadersAndSegmentCacheKey(t *testing.T) {
	ctx := context.Background()
	r := newRig(t)
	mediaDir := filepath.Join(r.dir, "subtitles")
	if err := os.MkdirAll(mediaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.p.files = pathguard.New([]string{mediaDir}).With(filepath.Join(r.dir, "uploads"))
	tool, _ := fakemedia.New(t)
	r.p.media = tool

	subPath := filepath.Join(mediaDir, "rotate.en.srt")
	if err := os.WriteFile(subPath, []byte("1\n00:00:01,000 --> 00:00:02,000\nRotate line.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := r.p.IngestPath(ctx, subPath, LocalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	r.run()

	arts, err := r.p.st.Read().CurrentArtifacts(ctx, res.Item.ID, "transcript")
	if err != nil || len(arts) == 0 {
		t.Fatal(err)
	}
	oldSnap := arts[len(arts)-1]

	// 模擬並行：執行 RetimeSubtitles 後（舊檔已刪除），仍以舊快照讀檔不應標為 corrupt。
	off := int64(500)
	if _, err := r.p.RetimeSubtitles(ctx, RetimeRequest{ItemID: res.Item.ID, OffsetMS: &off}); err != nil {
		t.Fatal(err)
	}
	tr, err := r.p.readTranscriptArtifact(ctx, oldSnap)
	if err != nil || len(tr.Cues) != 1 || tr.Cues[0].StartMS != 1500 {
		t.Fatalf("readTranscriptArtifact 輪替重讀失敗：%v, cues=%+v", err, tr.Cues)
	}
	cs, err := r.p.openCuesStream(ctx, oldSnap, CuesQuery{ToMS: -1})
	if err != nil {
		t.Fatalf("openCuesStream 輪替重讀失敗：%v", err)
	}
	_ = cs.Header
	curArt, err := r.p.st.Read().Artifact(ctx, oldSnap.ID)
	if err != nil || curArt.CorruptAt != nil {
		t.Errorf("不應誤判損毀：CorruptAt = %v, err=%v", curArt.CorruptAt, err)
	}

	// segment 快取鍵（split_timing_audio: auto）：補掛媒體後 stageKey 應改變，chunkParamsSHA 應維持不變。
	r.p.prompts = staticPrompts{}
	eff, err := ParseEffective(`{"timing":{"split_timing_audio":"auto"},"stages":{"segment":{"executor":"api","provider":"anthropic","model":"m","prompt":"segment-default","prompt_version":1}}}`)
	if err != nil {
		t.Fatal(err)
	}
	itBefore, _ := r.p.st.Read().ItemByID(ctx, res.Item.ID)
	jobBefore, err := r.p.prepareLLM(ctx, itBefore, StageSegment, eff, "")
	if err != nil {
		t.Fatal(err)
	}
	aud := filepath.Join(mediaDir, "seg.m4a")
	if err := os.WriteFile(aud, []byte("AUDIO-seg"), 0o644); err != nil {
		t.Fatal(err)
	}
	detAfter, err := r.p.AttachLocalMedia(ctx, AttachLocalMediaRequest{ItemID: res.Item.ID, Path: aud})
	if err != nil {
		t.Fatal(err)
	}
	jobAfter, err := r.p.prepareLLM(ctx, detAfter.Item, StageSegment, eff, "")
	if err != nil {
		t.Fatal(err)
	}
	if jobAfter.stageKey == jobBefore.stageKey {
		t.Errorf("補掛媒體後 segment stageKey 應改變，皆為 %q", jobAfter.stageKey)
	}
	if jobAfter.chunkParamsSHA != jobBefore.chunkParamsSHA {
		t.Errorf("chunkParamsSHA 應保持一致：%q vs %q", jobBefore.chunkParamsSHA, jobAfter.chunkParamsSHA)
	}
}
