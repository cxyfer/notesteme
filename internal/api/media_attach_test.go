package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/auth"
	"github.com/cxyfer/notesteme/internal/pipeline"
	"github.com/cxyfer/notesteme/internal/subtitle"
	"github.com/cxyfer/notesteme/internal/worker"
)

func (r *localRig) runWorker() {
	r.t.Helper()
	w := worker.New(r.q, r.p, r.clk, slog.New(slog.NewJSONHandler(io.Discard, nil)))
	if err := w.RunUntilIdle(context.Background()); err != nil {
		r.t.Fatalf("worker.RunUntilIdle：%v", err)
	}
}

func (r *localRig) ingestSubtitleFile(name, content string) string {
	r.t.Helper()
	p := filepath.Join(r.root, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
	rec := r.do("POST", "/api/items", `{"path":"`+p+`"}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 201 {
		r.t.Fatalf("新增 %s：%d %s", name, rec.Code, rec.Body)
	}
	id := decode[itemsBody](r.t, rec).Items[0].ID
	r.runWorker()
	return id
}

func (r *localRig) uploadMediaAttach(id, name, content string, fields map[string]string) *httptest.ResponseRecorder {
	r.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		_ = mw.WriteField(k, v)
	}
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := fw.Write([]byte(content)); err != nil {
		r.t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		r.t.Fatal(err)
	}
	return r.do("POST", "/api/items/"+id+"/media", buf.String(), r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", mw.FormDataContentType())
	}))
}

func TestAttachMediaLocalUploadURLAndStreamRange(t *testing.T) {
	r := newLocalRig(t, nil)
	srt := "1\n00:00:01,000 --> 00:00:03,000\nHello world.\n\n2\n00:00:04,000 --> 00:00:06,000\nSecond line.\n"
	id := r.ingestSubtitleFile("lecture.en.srt", srt)

	// 1. 本機路徑關聯 + offset_ms。
	vidPath := filepath.Join(r.root, "lecture.mp4")
	vidContent := "VIDEO-streamable-bytes-0123456789"
	if err := os.WriteFile(vidPath, []byte(vidContent), 0o644); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{"path": vidPath, "offset_ms": 500})
	rec := r.do("POST", "/api/items/"+id+"/media", string(body), r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 200 {
		t.Fatalf("POST /media (path) = %d %s", rec.Code, rec.Body)
	}
	det := decode[ItemDetail](t, rec)
	if det.Platform != "subtitle" || !strings.HasPrefix(det.Ref, "sub:") {
		t.Errorf("platform/ref 應維持不變：%s %s", det.Platform, det.Ref)
	}
	if det.AttachedMedia == nil || det.AttachedMedia.Kind != "local" || !det.AttachedMedia.HasVideo || !strings.HasPrefix(det.AttachedMedia.MediaURL, "/api/items/"+id+"/media?v=") {
		t.Fatalf("AttachedMedia = %+v", det.AttachedMedia)
	}

	// Range 串流 + 安全標頭。
	mrec := r.media(id, func(req *http.Request) { req.Header.Set("Range", "bytes=0-4") })
	if mrec.Code != 206 || mrec.Body.String() != "VIDEO" {
		t.Fatalf("Range = %d %q", mrec.Code, mrec.Body.String())
	}
	if mrec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		mrec.Header().Get("Content-Security-Policy") != "sandbox; default-src 'none'" ||
		mrec.Header().Get("Content-Type") != "video/mp4" {
		t.Errorf("headers = %v", mrec.Header())
	}

	// 檢查 offset_ms 500ms 已同步套用。
	cuesRec := r.do("GET", "/api/items/"+id+"/cues", "", r.owner(nil))
	if cuesRec.Code != 200 || !strings.Contains(cuesRec.Body.String(), "00:00:01.500") {
		t.Errorf("cues = %d %s", cuesRec.Code, cuesRec.Body.String())
	}

	// 2. multipart 上傳取代（先 reject 非媒體，再接受合法媒體）。
	badUp := r.uploadMediaAttach(id, "notmedia.txt", "PLAIN-TEXT", nil)
	if badUp.Code != 422 || decode[Error](t, badUp).Code != CodeUnsupportedMedia {
		t.Errorf("非媒體上傳應回 422 unsupported_media，得到 %d %s", badUp.Code, badUp.Body)
	}
	upRec := r.uploadMediaAttach(id, "audio.m4a", "AUDIO-uploaded-media", map[string]string{"offset_ms": "500"})
	if upRec.Code != 200 {
		t.Fatalf("multipart /media = %d %s", upRec.Code, upRec.Body)
	}
	upDet := decode[ItemDetail](t, upRec)
	if upDet.AttachedMedia == nil || upDet.AttachedMedia.Kind != "upload" || upDet.AttachedMedia.HasVideo || upDet.AttachedMedia.MediaURL == det.AttachedMedia.MediaURL {
		t.Fatalf("upload AttachedMedia = %+v", upDet.AttachedMedia)
	}
	// GET /api/items/{id} 也帶出 attached_media。
	getRec := r.do("GET", "/api/items/"+id, "", r.owner(nil))
	if getRec.Code != 200 {
		t.Fatalf("GET item = %d", getRec.Code)
	}
	gotDet := decode[ItemDetail](t, getRec)
	if gotDet.AttachedMedia == nil || gotDet.AttachedMedia.Kind != "upload" {
		t.Errorf("GET detail AttachedMedia = %+v", gotDet.AttachedMedia)
	}

	// 3. URL 關聯（YouTube）。
	urlRec := r.do("POST", "/api/items/"+id+"/media", `{"url":"https://www.youtube.com/watch?v=abc123xxxxx"}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if urlRec.Code != 200 {
		t.Fatalf("POST /media (url) = %d %s", urlRec.Code, urlRec.Body)
	}
	urlDet := decode[ItemDetail](t, urlRec)
	if urlDet.AttachedMedia == nil || urlDet.AttachedMedia.Kind != "youtube" || urlDet.AttachedMedia.ExternalID != "abc123xxxxx" || urlDet.AttachedMedia.MediaURL != "" {
		t.Errorf("url AttachedMedia = %+v", urlDet.AttachedMedia)
	}
}

func TestAttachMediaAndRetimeErrorsAndScopes(t *testing.T) {
	r := newLocalRig(t, nil)
	srt := "1\n00:00:01,000 --> 00:00:03,000\nHello world.\n"
	subID := r.ingestSubtitleFile("sub.en.srt", srt)
	vidID := r.ingestMediaFile("talk.mp4", "VIDEO")

	// 非純字幕項目拒絕 attach-media 與 retime（422）。
	vidPath := filepath.Join(r.root, "talk.mp4")
	rec := r.do("POST", "/api/items/"+vidID+"/media", `{"path":"`+vidPath+`"}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 422 {
		t.Errorf("非純字幕 attach-media = %d，預期 422", rec.Code)
	}
	rec = r.do("POST", "/api/items/"+vidID+"/subtitles/retime", `{"offset_ms":100}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 422 {
		t.Errorf("非純字幕 retime = %d，預期 422", rec.Code)
	}

	// 路徑在 root 之外回 403。
	outside := filepath.Join(t.TempDir(), "secret.mp4")
	_ = os.WriteFile(outside, []byte("VIDEO"), 0o644)
	rec = r.do("POST", "/api/items/"+subID+"/media", `{"path":"`+outside+`"}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 403 {
		t.Errorf("root 之外 = %d，預期 403", rec.Code)
	}

	// ScopeIngest 與 CSRF 檢查。
	if c := r.do("POST", "/api/items/"+subID+"/subtitles/retime", `{"offset_ms":200}`, r.token(auth.ScopeRead)).Code; c != 403 {
		t.Errorf("read scope retime = %d，預期 403", c)
	}
	if c := r.do("POST", "/api/items/"+subID+"/subtitles/retime", `{"offset_ms":200}`, r.token(auth.ScopeIngest)).Code; c != 200 {
		t.Errorf("ingest scope retime = %d，預期 200", c)
	}
	// 無 CSRF token 的 session POST 應回 403。
	noCSRF := r.do("POST", "/api/items/"+subID+"/subtitles/retime", `{"offset_ms":100}`, func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: r.sess})
	})
	if noCSRF.Code != 403 {
		t.Errorf("缺 CSRF = %d，預期 403", noCSRF.Code)
	}

	// 垃圾桶中的純字幕項目回 404 in_trash。
	if _, err := r.p.Trash(context.Background(), subID, pipeline.TrashOptions{}); err != nil {
		t.Fatal(err)
	}
	rec = r.do("POST", "/api/items/"+subID+"/media", `{"url":"https://www.youtube.com/watch?v=abc123xxxxx"}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 404 || decode[Error](t, rec).Code != CodeInTrash {
		t.Errorf("垃圾桶 attach-media = %d %s", rec.Code, rec.Body)
	}
	rec = r.do("POST", "/api/items/"+subID+"/subtitles/retime", `{"offset_ms":100}`, r.owner(func(req *http.Request) {
		req.Header.Set("Content-Type", "application/json")
	}))
	if rec.Code != 404 || decode[Error](t, rec).Code != CodeInTrash {
		t.Errorf("垃圾桶 retime = %d %s", rec.Code, rec.Body)
	}
	_ = subtitle.TimingSilence
}
