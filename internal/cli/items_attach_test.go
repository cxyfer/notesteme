package cli

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/cxyfer/notesteme/internal/app"
)

func TestItemsAttachMediaPathURLAndUpload(t *testing.T) {
	var gotAuth string
	var gotCT string
	api, url := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/items":
			writeJSON(w, 200, `{"items":[{"id":"sub-1","ref":"sub:talk.en.srt"}]}`)
		case r.Method == "POST" && r.URL.Path == "/api/items/sub-1/media":
			gotCT = r.Header.Get("Content-Type")
			writeJSON(w, 200, `{"id":"sub-1","ref":"sub:talk.en.srt","platform":"subtitle","external_id":"talk.en.srt","url":"","title":"talk","duration_s":60,"published_at":null,"lang_mixed":false,"overrides":{},"created_at":"2026-11-21T10:00:00Z","subscription_id":null,"read_state":"unread","stages":[],"sources":[],"reprobe":null,"better_source":null,"imported_from":null,"hub_origin":null,"attached_media":{"kind":"youtube","platform":"youtube","external_id":"abc123xxxxx","url":"https://www.youtube.com/watch?v=abc123xxxxx","has_video":true}}`)
		default:
			writeJSON(w, 404, `{"code":"not_found","message":"找不到"}`)
		}
	})

	// 1. 網址模式 + --offset-ms + --json。
	res, out, errOut := run(t, app.Env{}, "items", "attach-media", "sub:talk.en.srt", "https://youtu.be/abc123xxxxx", "--offset-ms", "500", "--json", "--server", url, "--token", "tok")
	if res.Code != 0 {
		t.Fatalf("url attach 失敗：%+v %s", res, errOut)
	}
	if gotAuth != "Bearer tok" {
		t.Errorf("auth = %q", gotAuth)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(api.bodies[len(api.bodies)-1]), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["url"] != "https://youtu.be/abc123xxxxx" || payload["offset_ms"] != float64(500) {
		t.Errorf("body = %+v", payload)
	}
	if !strings.Contains(out, `"attached_media"`) {
		t.Errorf("stdout 應為 ItemDetail JSON：%s", out)
	}

	// 2. 本機路徑模式。
	dir := shortTempDir(t)
	vid := filepath.Join(dir, "talk.mp4")
	if err := os.WriteFile(vid, []byte("VIDEO-BYTES"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, _, errOut = run(t, app.Env{}, "items", "attach-media", "sub-1", vid, "--align-silence", "--server", url, "--token", "tok")
	if res.Code != 0 {
		t.Fatalf("path attach 失敗：%+v %s", res, errOut)
	}
	if err := json.Unmarshal([]byte(api.bodies[len(api.bodies)-1]), &payload); err != nil {
		t.Fatal(err)
	}
	if payload["path"] != vid || payload["align_silence"] != true {
		t.Errorf("path body = %+v", payload)
	}

	// 3. --upload 模式（multipart 串流）。
	res, _, errOut = run(t, app.Env{}, "items", "attach-media", "sub-1", vid, "--upload", "--offset-ms", "-250", "--align-silence", "--server", url, "--token", "tok")
	if res.Code != 0 {
		t.Fatalf("upload attach 失敗：%+v %s", res, errOut)
	}
	_, params, err := mime.ParseMediaType(gotCT)
	if err != nil {
		t.Fatalf("Content-Type = %q: %v", gotCT, err)
	}
	gotUploadBody := api.bodies[len(api.bodies)-1]
	mr := multipart.NewReader(strings.NewReader(gotUploadBody), params["boundary"])
	fields := map[string]string{}
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p)
		fields[p.FormName()] = string(b)
	}
	if fields["file"] != "VIDEO-BYTES" || fields["offset_ms"] != "-250" || fields["align_silence"] != "true" {
		t.Errorf("multipart fields = %+v", fields)
	}

	// 4. 參數錯誤一律回 exit code 2。
	for _, args := range [][]string{
		{"items", "attach-media"},
		{"items", "attach-media", "sub-1"},
		{"items", "attach-media", "sub-1", "https://youtu.be/abc123xxxxx", "--upload"},
		{"items", "attach-media", "sub-1", "https://youtu.be/abc123xxxxx", "--align-silence"},
	} {
		if r, _, _ := run(t, app.Env{}, append(args, "--server", url, "--token", "tok")...); r.Code != 2 {
			t.Errorf("%v：code = %d，預期 2", args, r.Code)
		}
	}

	// 5. withHeaderTimeout 會建立較長 ResponseHeaderTimeout 而不更動原 Transport。
	be, err := openRemote(&globals{server: url, token: "tok"}, app.Env{})
	if err != nil {
		t.Fatal(err)
	}
	long := be.withHeaderTimeout(attachMediaTimeout)
	if got := be.hc.Transport.(*http.Transport).ResponseHeaderTimeout; got != remoteHeaderTimeout {
		t.Errorf("原 Transport timeout 被修改：%v", got)
	}
	if got := long.hc.Transport.(*http.Transport).ResponseHeaderTimeout; got != attachMediaTimeout {
		t.Errorf("長請求 timeout = %v，預期 %v", got, attachMediaTimeout)
	}
}
