package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/media"
	"github.com/cxyfer/notesteme/internal/pathguard"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/toolexec"
)

// newRenderItem 建立一部做到 metadata 的影音（原文語言 en），之後的字幕靠 seedVariant 寫入。
func newRenderItem(t *testing.T, r *rig) store.Item {
	t.Helper()
	it := r.ingest(watch, nil, StageMetadata)
	r.run()
	it, err := r.st.Read().ItemByID(context.Background(), it.ID)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestRenderInputBilingual(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantSource, "en", "raw one", "raw two")
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "We use Kafka.", "It is a log.")
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們用 Kafka。", "它是日誌。")

	for _, lang := range []string{"zh-Hant-TW", ""} { // 沒指定語言時，目標是最近的譯文
		in, err := r.p.RenderInput(ctx, it.ID, CuesQuery{Lang: lang, ToMS: -1})
		if err != nil {
			t.Fatal(err)
		}
		if in.Main.Variant != subtitle.VariantTranslated || in.Main.Lang != "zh-Hant-TW" || in.Orig == nil ||
			in.Orig.Variant != subtitle.VariantCorrected || in.Orig.Lang != "en" || in.Orig.Cues[0].Text != "We use Kafka." {
			t.Errorf("lang=%q：Main=%+v Orig=%+v", lang, in.Main, in.Orig)
		}
	}
	// 要原文語言本身：單語（譯文不能當原文）。
	in, err := r.p.RenderInput(ctx, it.ID, CuesQuery{Lang: "en", ToMS: -1})
	if err != nil || in.Orig != nil || in.Main.Variant != subtitle.VariantCorrected {
		t.Errorf("lang=en：%+v，%v", in, err)
	}
	// 時間範圍同時套用在原文。
	in, err = r.p.RenderInput(ctx, it.ID, CuesQuery{Lang: "zh-Hant-TW", FromMS: 2500, ToMS: -1})
	if err != nil || len(in.Main.Cues) != 1 || len(in.Orig.Cues) != 1 || in.Orig.Cues[0].Text != "It is a log." {
		t.Errorf("from：%+v，%v", in, err)
	}
	if _, err := r.p.RenderInput(ctx, it.ID, CuesQuery{Lang: "ja", ToMS: -1}); !errors.Is(err, ErrNoTranscript) {
		t.Errorf("沒有這個語言的字幕：%v", err)
	}
}

// 要輸出的是影音的原文語言時，匯入的外語版不會被當成原文配成雙語。
func TestRenderInputOriginalLanguageIsMonolingual(t *testing.T) {
	r := newRig(t)
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "We use Kafka.")
	seedVariant(t, r, it, subtitle.VariantEdited, "zh-Hant-TW", "我們用 Kafka。")
	in, err := r.p.RenderInput(context.Background(), it.ID, CuesQuery{Lang: "en", ToMS: -1})
	if err != nil || in.Orig != nil || in.Main.Lang != "en" {
		t.Errorf("Orig 應為 nil：%+v，%v", in, err)
	}
	in, err = r.p.RenderInput(context.Background(), it.ID, CuesQuery{Lang: "zh-Hant-TW", ToMS: -1})
	if err != nil || in.Orig == nil || in.Orig.Lang != "en" {
		t.Errorf("匯入的譯文應與原文配成雙語：%+v，%v", in, err)
	}
}

// 原文與目標語言相同（包括只差字形）時只輸出單語；原文語言取自原文那一邊的產出，不看 items.original_lang（這裡是 en）。
func TestRenderInputSameLanguageIsMonolingual(t *testing.T) {
	r := newRig(t)
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "zh-Hans", "这是一部视频")
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "這是一部影片")
	in, err := r.p.RenderInput(context.Background(), it.ID, CuesQuery{Lang: "zh-Hant-TW", ToMS: -1})
	if err != nil || in.Orig != nil || in.Main.Lang != "zh-Hant-TW" {
		t.Errorf("Orig 應為 nil：%+v，%v", in, err)
	}
}

func TestRenderInputPrefersEditedOriginal(t *testing.T) {
	r := newRig(t)
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "corrected")
	seedVariant(t, r, it, subtitle.VariantEdited, "en", "edited by hand")
	seedVariant(t, r, it, subtitle.VariantTranslated, "ja", "翻訳")
	in, err := r.p.RenderInput(context.Background(), it.ID, CuesQuery{Lang: "ja", ToMS: -1})
	if err != nil || in.Orig == nil || in.Orig.Variant != subtitle.VariantEdited {
		t.Errorf("原文應是 edited：%+v，%v", in.Orig, err)
	}
}

func TestResolveItem(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	it := newRenderItem(t, r)
	for _, s := range []string{it.ID, "yt:abc123xxxxx"} {
		got, err := r.p.ResolveItem(ctx, s)
		if err != nil || got.ID != it.ID {
			t.Errorf("ResolveItem(%q) = %v，%v", s, got.ID, err)
		}
	}
	for _, s := range []string{"yt:zzzzzzzzzzz", "nope", "local:x.mp4"} {
		if _, err := r.p.ResolveItem(ctx, s); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("ResolveItem(%q) err = %v，預期 ErrNotFound", s, err)
		}
	}
	if _, err := r.p.Trash(ctx, it.ID, TrashOptions{}); err != nil {
		t.Fatal(err)
	}
	var tr *InTrashError
	if _, err := r.p.ResolveItem(ctx, "yt:abc123xxxxx"); !errors.As(err, &tr) {
		t.Errorf("垃圾桶中的影音 err = %v", err)
	}
}

const importedSRT = "1\n00:00:00,000 --> 00:00:02,000\nWe use Apache Kafka.\n\n2\n00:00:02,000 --> 00:00:04,000\nIt is a log.\n"

func TestImportSubtitle(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "We use Kafka.", "It is a log.")
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們用 Kafka。", "它是日誌。")
	before := r.stage(it, StageTranslate)
	if before.Status != store.StatusDone || before.Message != "" {
		t.Fatalf("匯入前的 translate：%+v", before)
	}

	res, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(importedSRT), Lang: "en", Name: "/some/dir/fixed.srt"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Format != "srt" || res.Cues != 2 || !res.Flagged || res.Artifact.Variant != "edited" || res.Artifact.Lang != "en" {
		t.Fatalf("結果 = %+v", res)
	}
	var prov map[string]any
	if err := json.Unmarshal(res.Artifact.Provenance, &prov); err != nil {
		t.Fatal(err)
	}
	from, _ := prov["imported_from"].(map[string]any)
	if prov["executor"] != "human" || prov["stage"] != "import" || from["format"] != "srt" || from["name"] != "fixed.srt" || len(from["sha256"].(string)) != 64 {
		t.Errorf("來源紀錄 = %v", prov)
	}
	if strings.Contains(string(res.Artifact.Provenance), "/some/dir") {
		t.Error("來源紀錄不應含檔案的目錄")
	}
	if len(res.Artifact.Parents) != 1 {
		t.Errorf("parents = %v，預期上游的 corrected", res.Artifact.Parents)
	} else if up, _ := r.st.Read().Artifact(ctx, res.Artifact.Parents[0]); up.Variant != "corrected" {
		t.Errorf("上游 = %+v", up)
	}

	// 內容是 edited 變體，預設取用時優先（OUT-R2）。
	tr, err := r.p.Cues(ctx, it.ID, CuesQuery{Lang: "en", ToMS: -1})
	if err != nil || tr.Variant != subtitle.VariantEdited || tr.Cues[0].Text != "We use Apache Kafka." || tr.Cues[0].Timing != subtitle.TimingSource {
		t.Errorf("取用 = %+v，%v", tr, err)
	}
	// translate 標示過時，狀態與產出不動，其他步驟不動。
	after := r.stage(it, StageTranslate)
	if after.Status != store.StatusDone || after.ArtifactID != before.ArtifactID || after.Message != MsgSubtitlesUpdated ||
		len(after.Actions) != 1 || after.Actions[0] != ActionRetranslate || !after.FinishedAt.Equal(*before.FinishedAt) {
		t.Errorf("translate = %+v", after)
	}
	if c := r.stage(it, StageCorrect); c.Message != "" {
		t.Errorf("其他步驟不應被標示：%+v", c)
	}

	// 再匯入一次：新版本，舊版被取代。
	if _, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(importedSRT), Lang: "en"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := r.st.Read().ArtifactVersions(ctx, it.ID, "transcript", "edited", "en"); n != 2 {
		t.Errorf("edited 版本數 = %d，預期 2", n)
	}
}

func TestImportSubtitleDoesNotFlagWithoutForeignTranslation(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "We use Kafka.")
	// 沒有譯文：translate 維持 pending，沒有訊息。
	res, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(importedSRT)}) // lang 沿用原文語言 en
	if err != nil || res.Flagged || res.Artifact.Lang != "en" {
		t.Fatalf("%+v，%v", res, err)
	}
	if s := r.stage(it, StageTranslate); s.Status != store.StatusPending || s.Message != "" || len(s.Actions) != 0 {
		t.Errorf("translate = %+v", s)
	}
	// 匯入的語言與譯文同一種語言（修正過的譯文）：譯文不算過時。
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們用 Kafka。")
	res, err = r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(importedSRT), Lang: "zh-Hans"})
	if err != nil || res.Flagged {
		t.Errorf("同語言：%+v，%v", res, err)
	}
	if s := r.stage(it, StageTranslate); s.Message != "" {
		t.Errorf("translate = %+v", s)
	}
}

// 無法解析時不寫入任何東西（OUT-R15）。
func TestImportSubtitleRejectsBrokenFile(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantTranslated, "ja", "翻訳")
	artifacts := func() int {
		entries, _ := os.ReadDir(filepath.Join(r.dir, "artifacts", it.ID))
		return len(entries)
	}
	n0 := artifacts()
	broken := "1\n00:00:05,000 --> 00:00:06,000\nfirst\n\n2\n00:00:02,000 --> 00:00:01,000\nsecond\n"
	_, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(broken), Lang: "en"})
	var pe *subtitle.ParseError
	if !errors.As(err, &pe) || pe.Cue != 2 {
		t.Fatalf("err = %v，預期第 2 句的 ParseError", err)
	}
	if artifacts() != n0 {
		t.Error("失敗的匯入不應留下產出檔")
	}
	if arts, _ := r.st.Read().CurrentArtifacts(ctx, it.ID, "transcript"); len(arts) != 1 {
		t.Errorf("失敗的匯入不應新增產出：%+v", arts)
	}
	if s := r.stage(it, StageTranslate); s.Message != "" {
		t.Errorf("失敗的匯入不應標示過時：%+v", s)
	}

	var inv *InvalidError
	for name, req := range map[string]ImportRequest{
		"語言不正確": {Data: []byte(importedSRT), Lang: "not a lang"},
		"格式不認得": {Data: []byte(importedSRT), Lang: "en", Format: "docx"},
		"檔案太大":  {Data: bytes.Repeat([]byte("x"), MaxImportBytes+1), Lang: "en"},
	} {
		req.ItemID = it.ID
		if _, err := r.p.ImportSubtitle(ctx, req); !errors.As(err, &inv) {
			t.Errorf("%s：err = %v，預期 InvalidError", name, err)
		}
	}
	if _, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: "nope", Data: []byte(importedSRT), Lang: "en"}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("不存在的影音：%v", err)
	}
	if _, err := r.p.Trash(ctx, it.ID, TrashOptions{}); err != nil {
		t.Fatal(err)
	}
	var tr *InTrashError
	if _, err := r.p.ImportSubtitle(ctx, ImportRequest{ItemID: it.ID, Data: []byte(importedSRT), Lang: "en"}); !errors.As(err, &tr) {
		t.Errorf("垃圾桶中的影音：%v", err)
	}
}

// previewRunner 是 ffmpeg 與 ffprobe 的替身：執行緒安全，供單元與併發競態測試共用。
type previewRunner struct {
	mu      sync.Mutex
	calls   []toolexec.Cmd
	png     []byte
	probe   string
	ass     string // 最近一次預覽呼叫時 s.ass 的內容
	exit    int
	stderr  string
	runErr  error
	outFile string
	hook    func(ctx context.Context, c toolexec.Cmd) (toolexec.Result, error, bool)
}

func (p *previewRunner) Run(ctx context.Context, c toolexec.Cmd) (toolexec.Result, error) {
	p.mu.Lock()
	p.calls = append(p.calls, c)
	hook := p.hook
	probe := p.probe
	exit := p.exit
	stderr := p.stderr
	runErr := p.runErr
	outFile := p.outFile
	pngData := p.png
	p.mu.Unlock()

	if hook != nil {
		if res, err, handled := hook(ctx, c); handled {
			return res, err
		}
	}
	if strings.HasSuffix(c.Path, "ffprobe") {
		return toolexec.Result{Stdout: []byte(probe)}, nil
	}
	if runErr != nil {
		return toolexec.Result{}, runErr
	}
	if exit != 0 {
		if stderr == "" {
			stderr = "No such filter: 'ass'\n"
		}
		return toolexec.Result{ExitCode: exit, Stderr: []byte(stderr)}, nil
	}
	b, _ := os.ReadFile(filepath.Join(c.Dir, "s.ass"))
	p.mu.Lock()
	p.ass = string(b)
	p.mu.Unlock()
	out := outFile
	if out == "" {
		out = "out.png"
	}
	return toolexec.Result{}, os.WriteFile(filepath.Join(c.Dir, out), pngData, 0o600)
}

func (p *previewRunner) callCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *previewRunner) lastASS() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ass
}

func newPreviewRig(t *testing.T, pr *previewRunner) *rig {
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
	tool := media.New(pr, toolexec.Resolver{Config: cfg, Vars: map[string]string{}})
	return newRig(t, func(d *Deps) { d.Media = tool; d.Files = pathguard.Unrestricted() })
}

func makeValidPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 32, G: 32, B: 32, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// makePNGHeaderOnly 製作帶有指定寬高與 bitDepth/colorType 的 IHDR（選填附加 tRNS，用於 PNG bomb 與截斷測試）。
func makePNGHeaderOnly(w, h uint32, bitDepth, colorType byte, trns []byte) []byte {
	var buf bytes.Buffer
	buf.Write(pngMagic)
	writeChunk := func(typ string, data []byte) {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
		buf.Write(lenBuf[:])
		buf.WriteString(typ)
		buf.Write(data)
		crc := crc32.ChecksumIEEE(append([]byte(typ), data...))
		binary.BigEndian.PutUint32(lenBuf[:], crc)
		buf.Write(lenBuf[:])
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], w)
	binary.BigEndian.PutUint32(ihdr[4:8], h)
	ihdr[8] = bitDepth
	ihdr[9] = colorType
	writeChunk("IHDR", ihdr)
	if len(trns) > 0 {
		writeChunk("tRNS", trns)
	}
	return buf.Bytes()
}

var testPNG = makeValidPNG(1, 1)

func TestPreviewFrame(t *testing.T) {
	ctx := context.Background()
	pr := &previewRunner{png: testPNG}
	r := newPreviewRig(t, pr)
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "en", "We use Kafka.", "It is a log.")
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們用 Kafka。", "它是日誌。")
	style := subtitle.ASSStyle{
		Primary:     subtitle.ASSLine{Size: 36, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080"},
		Translation: subtitle.ASSLine{Size: 52, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080"},
		Layout:      subtitle.ASSLayout{Show: subtitle.ShowBoth, Order: subtitle.OrderTranslationFirst, TranslationAt: subtitle.AtStacked, Alignment: 2, MarginV: 48, BorderStyle: 1},
	}

	// at = 2.5 秒：第二句（2～4 秒）；用短代號指定影音；字型依語言補上。
	png, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: "yt:abc123xxxxx", Style: style, AtMS: 2500})
	if err != nil || !bytes.Equal(png, testPNG) {
		t.Fatalf("PreviewFrame = %d bytes，%v", len(png), err)
	}
	for _, want := range []string{"Style: Translation,Noto Sans CJK TC,52", "Style: Primary,Noto Sans,36", "它是日誌。", "It is a log."} {
		if !strings.Contains(pr.ass, want) {
			t.Errorf("s.ass 缺少 %q\n%s", want, pr.ass)
		}
	}
	// 線上影音沒有媒體：用合成畫布，工作目錄是 <data>/tmp 底下專用的目錄，用完就刪掉。
	call := pr.calls[len(pr.calls)-1]
	if !strings.Contains(strings.Join(call.Args, " "), "-f lavfi") || !strings.HasPrefix(call.Dir, filepath.Join(r.dir, "tmp", "preview-")) {
		t.Errorf("呼叫 = %+v", call)
	}
	if _, err := os.Stat(call.Dir); !os.IsNotExist(err) {
		t.Errorf("預覽的暫存目錄應已刪除：%v", err)
	}
	// 在所有字幕之後：取最近的一句（最後一句）。
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: it.ID, Style: style, AtMS: 3_000_000}); err != nil || !strings.Contains(pr.ass, "它是日誌。") {
		t.Errorf("最近的一句：%v\n%s", err, pr.ass)
	}

	// 影音沒有任何字幕：範例文字。
	fresh := r.ingest("https://www.youtube.com/watch?v=zzzzzzzzzzz", nil, StageMetadata)
	r.run()
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: fresh.ID, Style: style}); err != nil || !strings.Contains(pr.ass, previewSampleMain) {
		t.Errorf("範例文字：%v\n%s", err, pr.ass)
	}
}

func TestPreviewFrameFailures(t *testing.T) {
	ctx := context.Background()
	style := subtitle.ASSStyle{Layout: subtitle.ASSLayout{Alignment: 2}}

	pr := &previewRunner{png: []byte("not a png at all")}
	r := newPreviewRig(t, pr)
	it := newRenderItem(t, r)
	// 外部工具的失敗都是 *UpstreamError（502）；訊息不含工具的輸出，原始錯誤留在 Err。
	var up *UpstreamError
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: it.ID, Style: style}); !errors.As(err, &up) || !strings.Contains(up.Err.Error(), "PNG") {
		t.Errorf("輸出不是 PNG：%v", err)
	}
	pr.outFile = "wrong.png"
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: it.ID, Style: style}); !errors.As(err, &up) {
		t.Errorf("ffmpeg 沒有產生 out.png：%v", err)
	}
	pr.exit = 1
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: it.ID, Style: style}); !errors.As(err, &up) || !strings.Contains(up.Msg, "libass") || strings.Contains(up.Msg, "No such filter") {
		t.Errorf("ffmpeg 失敗：%v", err)
	}
	if _, err := r.p.PreviewFrame(ctx, PreviewRequest{Item: "yt:zzzzzzzzzzz", Style: style}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("不存在的影音：%v", err)
	}
	// 沒有 ffmpeg：501。
	bare := newRig(t)
	var ni *NotImplementedError
	if _, err := bare.p.PreviewFrame(ctx, PreviewRequest{Item: "x", Style: style}); !errors.As(err, &ni) {
		t.Errorf("沒有 media 工具：%v", err)
	}
}

// 本機影片有影像串流時抽真正的畫面；只有音訊、檔案不存在時改用合成畫布。
func TestPreviewVideoSelection(t *testing.T) {
	ctx := context.Background()
	pr := &previewRunner{}
	r := newPreviewRig(t, pr)
	file := filepath.Join(t.TempDir(), "lecture.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	it := store.Item{Platform: "local", ExternalID: "lecture.mp4", SourcePath: file}

	pr.probe = `{"streams":[{"index":0,"codec_type":"video","codec_name":"h264"},{"index":1,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"10","format_name":"mov,mp4"}}`
	if got := r.p.previewVideo(ctx, it); got == "" || filepath.Base(got) != "lecture.mp4" {
		t.Errorf("有影像串流：%q", got)
	}
	pr.probe = `{"streams":[{"index":0,"codec_type":"audio","codec_name":"aac"}],"format":{"duration":"10","format_name":"mov,mp4"}}`
	if got := r.p.previewVideo(ctx, it); got != "" {
		t.Errorf("只有音訊：%q", got)
	}
	it.SourcePath = filepath.Join(t.TempDir(), "missing.mp4")
	if got := r.p.previewVideo(ctx, it); got != "" {
		t.Errorf("檔案不存在：%q", got)
	}
	if got := r.p.previewVideo(ctx, store.Item{Platform: "youtube", ExternalID: "abc123xxxxx"}); got != "" {
		t.Errorf("線上影音：%q", got)
	}
}

func TestPreviewSyntheticAndSamples(t *testing.T) {
	ctx := context.Background()
	pr := &previewRunner{png: testPNG}
	r := newPreviewRig(t, pr)
	style := subtitle.ASSStyle{
		Primary:     subtitle.ASSLine{Size: 36, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080"},
		Translation: subtitle.ASSLine{Size: 52, Color: "#FFFFFF", OutlineColor: "#000000", BackColor: "#00000080"},
		Layout:      subtitle.ASSLayout{Show: subtitle.ShowBoth, Order: subtitle.OrderTranslationFirst, TranslationAt: subtitle.AtStacked, Alignment: 2, MarginV: 48, BorderStyle: 1},
	}

	// 無 item 預設合成畫布預覽（雙語、zh-Hant + en），第二次同鍵命中快取不重跑 ffmpeg。
	res, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style})
	if err != nil {
		t.Fatalf("無 item 預覽失敗：%v", err)
	}
	if res.FrameSource != "canvas" || res.CaptionSource != "sample" || !bytes.Equal(res.PNG, testPNG) {
		t.Fatalf("回傳結果異常：source=%s captions=%s len=%d", res.FrameSource, res.CaptionSource, len(res.PNG))
	}
	if ass := pr.lastASS(); !strings.Contains(ass, "Style: Translation,Noto Sans CJK TC,52") || !strings.Contains(ass, "Style: Primary,Noto Sans,36") || !strings.Contains(ass, previewSampleMain) || !strings.Contains(ass, previewSampleOrig) {
		t.Errorf("預設雙語 ASS 不符：\n%s", ass)
	}
	callsAfterFirst := pr.callCount()
	res2, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style})
	if err != nil || !bytes.Equal(res2.PNG, testPNG) || res2.FrameSource != "canvas" || res2.CaptionSource != "sample" {
		t.Fatalf("快取命中異常：%v", err)
	}
	if pr.callCount() != callsAfterFirst {
		t.Errorf("快取命中不應重跑 ffmpeg：calls %d -> %d", callsAfterFirst, pr.callCount())
	}

	// 各語言對應字型與範例句（含裸 zh / zh-Hans / zh-Hant / zh-yue / yue / ja / ko / en）。
	for _, tc := range []struct {
		lang       string
		sourceLang string
		wantTFont  string
		wantPFont  string
		wantMain   string
		wantOrig   string
	}{
		{"zh", "en", "Noto Sans CJK SC", "Noto Sans", "字幕样式预览", "Subtitle style preview"},
		{"zh-Hans-CN", "ja", "Noto Sans CJK SC", "Noto Sans CJK JP", "字幕样式预览", "原文サンプル"},
		{"zh-Hant-TW", "zh-Hant-HK", "Noto Sans CJK TC", "Noto Sans CJK TC", "字幕樣式預覽", "原文範例"},
		{"zh-yue", "ko", "Noto Sans CJK TC", "Noto Sans CJK KR", "字幕樣式預覽", "원문 샘플"},
		{"yue", "en", "Noto Sans CJK TC", "Noto Sans", "字幕樣式預覽", "Subtitle style preview"},
		{"ja", "en", "Noto Sans CJK JP", "Noto Sans", "字幕スタイルのプレビュー", "Subtitle style preview"},
		{"ko", "en", "Noto Sans CJK KR", "Noto Sans", "자막 스타일 미리보기", "Subtitle style preview"},
	} {
		// 每個子案例使用獨立快取，確保會寫出 s.ass 供驗證
		r.p.previewCache = newPreviewCache()
		_, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style, Lang: tc.lang, SourceLang: tc.sourceLang})
		if err != nil {
			t.Fatalf("lang=%s source=%s: %v", tc.lang, tc.sourceLang, err)
		}
		ass := pr.lastASS()
		if !strings.Contains(ass, "Style: Translation,"+tc.wantTFont+",") || !strings.Contains(ass, "Style: Primary,"+tc.wantPFont+",") {
			t.Errorf("lang=%s source=%s 字型不符：\n%s", tc.lang, tc.sourceLang, ass)
		}
		if !strings.Contains(ass, tc.wantMain) || !strings.Contains(ass, tc.wantOrig) {
			t.Errorf("lang=%s source=%s 範例句不符：\n%s", tc.lang, tc.sourceLang, ass)
		}
	}

	// 單語模式 + ShowPrimary：套用有效語言至 Primary 層，且只輸出單語 Dialogue。
	primaryOnly := style
	primaryOnly.Layout.Show = subtitle.ShowPrimary
	if _, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: primaryOnly, SourceLang: "ja", SampleMode: "single"}); err != nil {
		t.Fatal(err)
	}
	if ass := pr.lastASS(); !strings.Contains(ass, "Style: Primary,Noto Sans CJK JP,") || !strings.Contains(ass, "字幕スタイルのプレビュー") {
		t.Errorf("單語 ShowPrimary ASS 不符：\n%s", ass)
	}

	// 單語真實影音項目 + ShowPrimary：origLang 對齊 in.Main.Lang（與 OpenRender 一致）。
	it := newRenderItem(t, r)
	seedVariant(t, r, it, subtitle.VariantCorrected, "ja", "こんにちは。")
	resItem, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Item: it.ID, Style: primaryOnly})
	if err != nil {
		t.Fatal(err)
	}
	if resItem.CaptionSource != "item" || !strings.Contains(pr.lastASS(), "Style: Primary,Noto Sans CJK JP,") {
		t.Errorf("真實單語影音 ShowPrimary 字型應為 JP：\n%s", pr.lastASS())
	}

	// 自訂文字正規化、ASS 覆寫碼跳脫與超限檢查。
	if _, err := r.p.PreviewFrameResult(ctx, PreviewRequest{
		Style:      style,
		SampleMain: "  {\\b1}測試\u202e\r\n\n  第二行  ",
		SampleOrig: "Orig\\N{tag}",
	}); err != nil {
		t.Fatal(err)
	}
	ass := pr.lastASS()
	if strings.Contains(ass, "{\\b1}") || strings.Contains(ass, "\u202e") || !strings.Contains(ass, "｛＼b1｝測試\\N第二行") {
		t.Errorf("自訂文字未正確清理或跳脫：\n%s", ass)
	}
	if _, err := NormalizePreviewSampleText(strings.Repeat("字", 201)); !errors.Is(err, ErrInvalidSampleText) {
		t.Errorf("超過 200 runes 應失敗：%v", err)
	}
	if _, err := NormalizePreviewSampleText("1\n2\n3\n4"); !errors.Is(err, ErrInvalidSampleText) {
		t.Errorf("超過 3 行應失敗：%v", err)
	}
	if got, err := NormalizePreviewSampleText(" \r\n\t "); err != nil || got != "" {
		t.Errorf("全空白應回退空字串：got=%q err=%v", got, err)
	}
}

func TestPreviewReadPNGBoundsAndErrorCategories(t *testing.T) {
	ctx := context.Background()
	style := subtitle.ASSStyle{Layout: subtitle.ASSLayout{Alignment: 2}}

	// 1) readPNG 邊界：截斷 PNG、寬度 > 8192、16-bit RGBA PNG bomb（4096x2048 × 8 = 64 MiB > 32 MiB）皆拒收；8-bit 1x1 通過。
	tmp := t.TempDir()
	writeTmp := func(name string, b []byte) string {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := readPNG(writeTmp("valid.png", testPNG)); err != nil {
		t.Fatalf("合法 PNG 應通過：%v", err)
	}
	// 帶正確 PNG magic 與 IHDR 但沒有 IDAT/IEND 的截斷圖
	if _, err := readPNG(writeTmp("trunc.png", makePNGHeaderOnly(10, 10, 8, 6, nil))); err == nil {
		t.Error("截斷 PNG 應被拒絕")
	}
	// 寬度超過 8192
	if _, err := readPNG(writeTmp("wide.png", makePNGHeaderOnly(8193, 1, 8, 6, nil))); err == nil {
		t.Error("寬度 > 8192 應被拒絕")
	}
	// 16-bit RGBA (colorType=6, bitDepth=16): 4096x2048 = 8,388,608 px <= 32M px，但 8 bytes/px = 64 MiB > 32 MiB
	if _, err := readPNG(writeTmp("bomb16.png", makePNGHeaderOnly(4096, 2048, 16, 6, nil))); err == nil {
		t.Error("16-bit RGBA PNG bomb（64 MiB 解碼緩衝）應被拒絕")
	}
	// 8-bit RGBA 8192x2048 = 16,777,216 px × 4 = 64 MiB > 32 MiB 亦拒絕
	if _, err := readPNG(writeTmp("bomb8.png", makePNGHeaderOnly(8192, 2048, 8, 6, nil))); err == nil {
		t.Error("8-bit RGBA 64 MiB 解碼緩衝應被拒絕")
	}
	// 16-bit 灰階 + tRNS（colorType=0, bitDepth=16）：3840x2160 解碼會展開成 NRGBA64（~63.3 MiB > 32 MiB）必須拒收
	if _, err := readPNG(writeTmp("gray16-trns.png", makePNGHeaderOnly(3840, 2160, 16, 0, []byte{0, 0}))); err == nil || !strings.Contains(err.Error(), "解碼緩衝") {
		t.Errorf("16-bit 灰階 + tRNS 應因解碼緩衝超限被拒絕，實際：%v", err)
	}
	// 8-bit 灰階 + tRNS（colorType=0, bitDepth=8）：4096x2049 解碼會展開成 NRGBA（> 32 MiB）必須拒收
	if _, err := readPNG(writeTmp("gray8-trns.png", makePNGHeaderOnly(4096, 2049, 8, 0, []byte{0, 0}))); err == nil || !strings.Contains(err.Error(), "解碼緩衝") {
		t.Errorf("8-bit 灰階 + tRNS 應因解碼緩衝超限被拒絕，實際：%v", err)
	}

	// 2) 502 四類淨化訊息與失敗不入快取
	pr := &previewRunner{png: makePNGHeaderOnly(10, 10, 8, 6, nil)}
	r := newPreviewRig(t, pr)
	var up *UpstreamError
	if _, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style}); !errors.As(err, &up) || up.Msg != "ffmpeg 沒有產生可用的預覽圖。" {
		t.Fatalf("截斷 PNG 應回不可用預覽圖 502：%v", err)
	}
	// 修復輸出後重試應成功（確認前次失敗沒進快取）
	pr.mu.Lock()
	pr.png = testPNG
	pr.mu.Unlock()
	if res, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style}); err != nil || !bytes.Equal(res.PNG, testPNG) {
		t.Fatalf("前次失敗不應快取，重試應成功：%v", err)
	}

	// 多行 stderr 缺 libass vs 一般 ffmpeg 失敗 vs 缺 ffmpeg 執行檔
	pr2 := &previewRunner{exit: 1, stderr: "[AVFilterGraph] No such filter: 'ass'\nError opening output files\n"}
	r2 := newPreviewRig(t, pr2)
	if _, err := r2.p.PreviewFrameResult(ctx, PreviewRequest{Style: style}); !errors.As(err, &up) || !strings.Contains(up.Msg, "libass") {
		t.Errorf("多行缺 libass 訊息不符：%v", err)
	}
	pr2.mu.Lock()
	pr2.stderr = "Invalid data found when processing input\n"
	pr2.mu.Unlock()
	if _, err := r2.p.PreviewFrameResult(ctx, PreviewRequest{Style: style, Background: "light"}); !errors.As(err, &up) || up.Msg != "ffmpeg 渲染預覽失敗，請檢查媒體檔或稍後再試。" {
		t.Errorf("一般 ffmpeg 失敗訊息不符：%v", err)
	}
	noFFmpegTool := media.New(pr2, toolexec.Resolver{Config: map[string]string{"ffmpeg": filepath.Join(t.TempDir(), "missing-ffmpeg")}, Vars: map[string]string{}})
	rNoFF := newRig(t, func(d *Deps) { d.Media = noFFmpegTool; d.Files = pathguard.Unrestricted() })
	if _, err := rNoFF.p.PreviewFrameResult(ctx, PreviewRequest{Style: style, Background: "contrast"}); !errors.As(err, &up) || up.Msg != "無法執行 ffmpeg，請確認已安裝（可執行 notesteme doctor）。" {
		t.Errorf("缺 ffmpeg 訊息不符：%v", err)
	}
}

func TestPreviewCacheLRUAndCoalescing(t *testing.T) {
	// 1) LRU 容量、位元組淘汰與單筆 > maxEntryBytes 不入快取
	c := newPreviewCacheWithLimits(2, 10, 6)
	k1 := [32]byte{1}
	k2 := [32]byte{2}
	k3 := [32]byte{3}
	kBig := [32]byte{4}
	var calls atomic.Int32
	mkRender := func(payload []byte) func(context.Context) (PreviewResult, error) {
		return func(context.Context) (PreviewResult, error) {
			calls.Add(1)
			return PreviewResult{PNG: payload, FrameSource: "canvas", CaptionSource: "sample"}, nil
		}
	}
	ctx := context.Background()
	if _, err := c.getOrRender(ctx, k1, nil, mkRender([]byte("12345"))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.getOrRender(ctx, k2, nil, mkRender([]byte("abcde"))); err != nil {
		t.Fatal(err)
	}
	// 命中 k1 使 k1 成為 MRU，再插 k3（5 bytes）應淘汰 k2
	if _, err := c.getOrRender(ctx, k1, nil, mkRender([]byte("12345"))); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("k1 應命中快取，calls=%d", calls.Load())
	}
	if _, err := c.getOrRender(ctx, k3, nil, mkRender([]byte("zzzzz"))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.getOrRender(ctx, k2, nil, mkRender([]byte("abcde"))); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 4 {
		t.Fatalf("k2 應已被淘汰並重算，calls=%d", calls.Load())
	}
	// 超過單筆上限（7 > 6）直接回傳不入快取
	if _, err := c.getOrRender(ctx, kBig, nil, mkRender([]byte("1234567"))); err != nil {
		t.Fatal(err)
	}
	if _, err := c.getOrRender(ctx, kBig, nil, mkRender([]byte("1234567"))); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 6 {
		t.Fatalf("超過單筆上限不應入快取，calls=%d", calls.Load())
	}

	// 2) 雙同鍵並行只跑 1 次 ffmpeg（屏障驗證）
	started := make(chan struct{})
	release := make(chan struct{})
	var runs atomic.Int32
	pr := &previewRunner{
		png: testPNG,
		hook: func(ctx context.Context, c toolexec.Cmd) (toolexec.Result, error, bool) {
			if runs.Add(1) == 1 {
				close(started)
				<-release
			}
			return toolexec.Result{}, os.WriteFile(filepath.Join(c.Dir, "out.png"), testPNG, 0o600), true
		},
	}
	r := newPreviewRig(t, pr)
	style := subtitle.ASSStyle{Layout: subtitle.ASSLayout{Alignment: 2}}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style})
		errs <- err
	}()
	<-started
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, err := r.p.PreviewFrameResult(ctx, PreviewRequest{Style: style})
		errs <- err
	}()
	// 確保第二個請求已進入等待再釋放
	time.Sleep(20 * time.Millisecond)
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("並行同鍵失敗：%v", err)
		}
	}
	if runs.Load() != 1 {
		t.Fatalf("雙同鍵並行應只跑 1 次 ffmpeg，實際 %d 次", runs.Load())
	}

	// 3) 最後等待者取消、舊 worker 尚未退出前新同鍵請求到達 → 立刻啟動新 flight 並成功
	c2 := newPreviewCache()
	slots := make(chan struct{}, 2)
	key := [32]byte{9}
	w1Started := make(chan struct{})
	w1Exit := make(chan struct{})
	var attempt atomic.Int32
	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := c2.getOrRender(ctx1, key, slots, func(rctx context.Context) (PreviewResult, error) {
			attempt.Add(1)
			close(w1Started)
			<-rctx.Done()
			// 刻意拖延舊 worker 退出，模擬取消後舊進程尚未收尾時新請求到達
			<-w1Exit
			return PreviewResult{}, rctx.Err()
		})
		err1Ch <- err
	}()
	<-w1Started
	cancel1()
	if err := <-err1Ch; !errors.Is(err, context.Canceled) {
		t.Fatalf("ctx1 應回 Canceled：%v", err)
	}
	// 此時舊 worker 尚未退出（仍佔 1 個 slot），新同鍵請求應能立刻建 flight2 並成功
	res, err := c2.getOrRender(context.Background(), key, slots, func(context.Context) (PreviewResult, error) {
		attempt.Add(1)
		return PreviewResult{PNG: testPNG, FrameSource: "canvas", CaptionSource: "sample"}, nil
	})
	if err != nil || !bytes.Equal(res.PNG, testPNG) {
		t.Fatalf("flight2 應成功：%v", err)
	}
	close(w1Exit)
	// 等待舊 worker 釋放 slot
	deadline := time.Now().Add(time.Second)
	for len(slots) != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(slots) != 0 {
		t.Fatalf("舊 worker 退出後不應洩漏 slot：len=%d", len(slots))
	}

	// 4) 經由正式 getOrRender 取消路徑驗證：舊 worker1 先完成刪鍵 → 新 flight2 插入 → 舊等待者執行取消清理時絕不誤刪 flight2
	c3 := newPreviewCache()
	key3 := [32]byte{10}
	w1In := make(chan struct{})
	w1Release := make(chan struct{})
	waiterPaused := make(chan struct{})
	waiterResume := make(chan struct{})
	var hookOnce sync.Once
	c3.onWaiterCanceled = func() {
		hookOnce.Do(func() {
			close(waiterPaused)
			<-waiterResume
		})
	}
	ctxOld, cancelOld := context.WithCancel(context.Background())
	oldErrCh := make(chan error, 1)
	go func() {
		_, err := c3.getOrRender(ctxOld, key3, nil, func(context.Context) (PreviewResult, error) {
			close(w1In)
			<-w1Release
			return PreviewResult{}, errors.New("transient failure")
		})
		oldErrCh <- err
	}()
	<-w1In
	// 取消舊等待者並停在進鎖前，接著讓舊 worker1 失敗退出（刪除 key3 且不入快取）
	cancelOld()
	<-waiterPaused
	close(w1Release)
	deadline3 := time.Now().Add(time.Second)
	for time.Now().Before(deadline3) {
		c3.mu.Lock()
		_, exists := c3.inflight[key3]
		c3.mu.Unlock()
		if !exists {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	// 插入新 flight2 並停在執行中
	w2In := make(chan struct{})
	w2Release := make(chan struct{})
	var flight2Runs atomic.Int32
	f2Done := make(chan error, 1)
	go func() {
		_, err := c3.getOrRender(context.Background(), key3, nil, func(context.Context) (PreviewResult, error) {
			flight2Runs.Add(1)
			close(w2In)
			<-w2Release
			return PreviewResult{PNG: testPNG, FrameSource: "canvas", CaptionSource: "sample"}, nil
		})
		f2Done <- err
	}()
	<-w2In
	// 放行舊等待者的正式取消清理路徑，完成後檢查 flight2 仍在且第 3 個同鍵請求能合併進 flight2
	close(waiterResume)
	if err := <-oldErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("舊等待者應回 Canceled：%v", err)
	}
	c3.mu.Lock()
	still := c3.inflight[key3]
	c3.mu.Unlock()
	if still == nil {
		t.Fatalf("舊等待者的正式取消路徑誤刪了新 flight2")
	}
	f3Done := make(chan error, 1)
	go func() {
		_, err := c3.getOrRender(context.Background(), key3, nil, func(context.Context) (PreviewResult, error) {
			flight2Runs.Add(1)
			return PreviewResult{PNG: testPNG, FrameSource: "canvas", CaptionSource: "sample"}, nil
		})
		f3Done <- err
	}()
	// 等待 f3 掛上 flight2（waiters == 2）再釋放 flight2
	deadline4 := time.Now().Add(time.Second)
	for time.Now().Before(deadline4) {
		c3.mu.Lock()
		w := still.waiters
		c3.mu.Unlock()
		if w >= 2 {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	close(w2Release)
	if err := <-f2Done; err != nil {
		t.Fatalf("flight2 應成功：%v", err)
	}
	if err := <-f3Done; err != nil {
		t.Fatalf("f3 應合併進 flight2 並成功：%v", err)
	}
	if flight2Runs.Load() != 1 {
		t.Fatalf("flight2 若未被誤刪，render 只應執行 1 次，實際 %d 次", flight2Runs.Load())
	}
}
