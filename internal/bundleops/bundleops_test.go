package bundleops

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/bundle"
	"github.com/cxyfer/notesteme/internal/profile"
	"github.com/cxyfer/notesteme/internal/source"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

var testNow = time.Date(2026, 11, 23, 0, 0, 0, 0, time.UTC)

func TestContainsPath(t *testing.T) {
	for _, c := range []struct {
		hay, needle string
		want        bool
	}{
		{`"/data/x"`, "/data", true},
		{`"/data"`, "/data", true},
		{`/database`, "/data", false},
		{`/home/u/data`, "/data", false},
		{`x /data\\y`, "/data", true},
		{`/datax /data.`, "/data", false},
		{`/datax /data `, "/data", true},
		{``, "/data", false},
	} {
		if got := ContainsPath([]byte(c.hay), c.needle); got != c.want {
			t.Errorf("ContainsPath(%q, %q) = %v", c.hay, c.needle, got)
		}
	}
}

func TestFileName(t *testing.T) {
	for in, want := range map[string]string{
		"yt:abc":                "yt-abc.notesteme.zip",
		"bili:BV1x/p2":          "bili-BV1x-p2.notesteme.zip",
		"local:講座 1.mp4":        "local----1-mp4.notesteme.zip",
		"":                      "item.notesteme.zip",
		strings.Repeat("a", 90): strings.Repeat("a", 80) + ".notesteme.zip",
	} {
		if got := FileName(in); got != want {
			t.Errorf("FileName(%q) = %q，預期 %q", in, got, want)
		}
	}
}

func TestSanitizeProvenance(t *testing.T) {
	cases := map[string]string{
		`not json`:                             `{}`,
		`[1]`:                                  `{}`,
		`{"cookies":"x","cookies_used":false}`: `{"cookies_used":true}`,
		`{"cookie_file":"","a":1}`:             `{"a":1,"cookies_used":false}`,
		`{"access_token":"t","client_secret":"s","password":"p","auth":"a","b":"ok"}`:                        `{"b":"ok"}`,
		`{"u":"http://localhost:1/x","v":"https://[::1]/x","w":"https://example.com/a?b=c#d","x":"ftp://h"}`: `{"w":"https://example.com/a"}`,
		`{"p":"~/x/y.txt","q":"\\\\server\\share\\f.txt","r":"relative/ok"}`:                                 `{"p":"y.txt","q":"f.txt","r":"relative/ok"}`,
		`{"n":[{"api_key":"k","x":"/a/b"}]}`:                                                                 `{"n":[{"x":"b"}]}`,
		`{"input_tokens":3,"max_tokens":4}`:                                                                  `{"input_tokens":3,"max_tokens":4}`,
		// 安全修補 B：審查列出的漏網鍵名（camelCase、*_key、*Token）。
		`{"accessToken":"AAA","hubToken":"BBB","private_key":"CCC","access_key":"DDD","sessionId":"EEE","api_key":"FFF","refreshToken":"GGG","x-api-key":"HHH","clientSecret":"III","db.password":"JJJ","ok":1}`: `{"ok":1}`,
		// 合法的欄位要留下：計數、快取鍵、重點、作者、needs_auth。
		`{"max_input_tokens":1,"output_tokens":2,"cache_key":"c","key_points":3,"author":"a","needs_auth":false,"keyframes":4}`: `{"author":"a","cache_key":"c","key_points":3,"keyframes":4,"max_input_tokens":1,"needs_auth":false,"output_tokens":2}`,
	}
	for in, want := range cases {
		got := string(SanitizeProvenance(json.RawMessage(in)))
		if got != want {
			t.Errorf("SanitizeProvenance(%s) = %s，預期 %s", in, got, want)
		}
	}
}

func TestImportProvenanceOverridesBundleFields(t *testing.T) {
	raw := json.RawMessage(`{"executor":"agent","verified":true,"model_verified":true,"imported_from":{"instance_id":"evil"}}`)
	out, err := ImportProvenance(raw, bundle.CreatedBy{InstanceID: "i", AppVersion: "v"}, "s", testNow)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(out, &m)
	from := m["imported_from"].(map[string]any)
	if m["verified"] != false || m["model_verified"] != false || from["instance_id"] != "i" || from["bundle_sha256"] != "s" {
		t.Errorf("provenance = %s", out)
	}
	out, _ = ImportProvenance(json.RawMessage(`{"executor":"api","model_verified":true}`), bundle.CreatedBy{}, "s", testNow)
	if strings.Contains(string(out), "model_verified") {
		t.Errorf("非 agent 的 model_verified 應移除：%s", out)
	}
	// 偽造 executor=hub 須降級為 import 並保留原欄位改名
	forged := json.RawMessage(`{"executor":"hub","hub_origin":{"url":"https://hub.example"}}`)
	out, err = ImportProvenance(forged, bundle.CreatedBy{InstanceID: "i", AppVersion: "v"}, "s", testNow)
	if err != nil {
		t.Fatal(err)
	}
	m = map[string]any{}
	_ = json.Unmarshal(out, &m)
	if m["executor"] != ExecutorImport || m["imported_executor"] != SourceHub || m["hub_origin"] != nil || m["imported_hub_origin"] == nil {
		t.Errorf("偽造 hub provenance 未降級：%s", out)
	}
}

func TestIsSecretKey(t *testing.T) {
	for k, want := range map[string]bool{
		"api_key": true, "apiKey": true, "X-Api-Key": true, "accessToken": true, "access_key": true, "private_key": true,
		"refresh-token": true, "client_secret": true, "PASSWORD": true, "auth": true, "Authorization": true, "credentials": true,
		"sessionId": true, "token": true, "tokens_token": true, "NOTESTEME_HUB_TOKEN": true, "NOTESTEME_ANTHROPIC_API_KEY": true,
		"max_tokens": false, "input_tokens": false, "max_input_tokens": false, "cache_key": false, "key_points": false,
		"author": false, "needs_auth": false, "key": false, "model": false, "NOTESTEME_MAX_TOKENS": false,
	} {
		if got := IsSecretKey(k); got != want {
			t.Errorf("IsSecretKey(%q) = %v，預期 %v", k, got, want)
		}
	}
}

func TestConflict(t *testing.T) {
	now := time.Now()
	live := store.Item{ID: "id-live", Platform: "youtube", ExternalID: "abc123xxxxx"}
	trashed := store.Item{ID: "id-trash", Platform: "youtube", ExternalID: "abc123xxxxx", DeletedAt: &now}
	if err := Conflict(live, false, false); err != nil {
		t.Errorf("沒有找到 = %v", err)
	}
	if err := Conflict(live, true, true); err != nil {
		t.Errorf("add_versions = %v", err)
	}
	var ce *ConflictError
	if err := Conflict(live, true, false); !errors.As(err, &ce) || ce.Code != CodeBundleItemExists || ce.ItemID != "id-live" ||
		!strings.Contains(ce.Message, "yt:abc123xxxxx") {
		t.Errorf("已存在 = %#v", err)
	}
	for _, add := range []bool{false, true} {
		if err := Conflict(trashed, true, add); !errors.As(err, &ce) || ce.Code != CodeBundleItemInTrash || ce.ItemID != "" {
			t.Errorf("垃圾桶（add=%v）= %#v", add, err)
		}
	}
	if ce := ExistsConflict(trashed); ce.Code != CodeBundleItemInTrash || ce.ItemID != "" {
		t.Errorf("ExistsConflict(垃圾桶) = %#v", ce)
	}
	if ce := ExistsConflict(store.Item{}); ce.Code != CodeBundleItemExists || ce.ItemID != "" {
		t.Errorf("ExistsConflict(零值) = %#v", ce)
	}
}

func TestStageForArtifactAndValidation(t *testing.T) {
	cases := [][3]string{
		{KindTranscript, string(subtitle.VariantSource), profile.StageTranscript},
		{KindTranscript, string(subtitle.VariantNormalized), profile.StageNormalize},
		{KindTranscript, string(subtitle.VariantSegmented), profile.StageSegment},
		{KindTranscript, string(subtitle.VariantCorrected), profile.StageCorrect},
		{KindTranscript, string(subtitle.VariantTranslated), profile.StageTranslate},
		{KindTranscript, string(subtitle.VariantProofread), profile.StageProofread},
		{KindTranscript, string(subtitle.VariantEdited), ""},
		{KindNote, "", profile.StageNote},
		{KindChapters, "", profile.StageChapters},
		{KindSponsorSegments, "", profile.StageSponsorBlock},
		{KindFrames, "", profile.StageFrames},
		{"unknown", "", ""},
	}
	for _, c := range cases {
		if got := StageForArtifact(c[0], c[1]); got != c[2] {
			t.Errorf("StageForArtifact(%q, %q) = %q，預期 %q", c[0], c[1], got, c[2])
		}
	}
	if err := ValidateManifestItem(bundle.Item{Platform: source.PlatformLocal, ExternalID: "not-sha"}); err == nil {
		t.Error("非 sha256 的本機影音應拒絕")
	}
	if err := ValidateManifestItem(bundle.Item{Platform: source.PlatformBilibili, ExternalID: "BV1", Part: 0}); err == nil {
		t.Error("缺分P 的 Bilibili 影片應拒絕")
	}
	if err := ValidateManifestItem(bundle.Item{Platform: source.PlatformYouTube, ExternalID: "abc123xxxxx"}); err != nil {
		t.Errorf("合法 YouTube item 失敗：%v", err)
	}
	if !ValidLocalName("lecture.mp4") || ValidLocalName("../x") || ValidLocalName("a/b") || ValidLocalName("") {
		t.Error("ValidLocalName 判斷異常")
	}
	if _, ok := ParseDate("2026-11-23"); !ok {
		t.Error("ParseDate YYYY-MM-DD 應成功")
	}
	if _, ok := ParseDate("bad-date"); ok {
		t.Error("ParseDate 非法字串應失敗")
	}
	if TruncateRunes("ab\xffc", 2) != "ab" {
		t.Error("TruncateRunes 未清理非法 UTF-8 或未截斷")
	}
}

func TestFileHelpersAndLeakCheck(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	secret := "super-secret-value-987654321"
	payload := strings.Repeat("x", 70<<10) + secret + "tail"
	if err := WriteFileSync(p, []byte(payload)); err != nil {
		t.Fatal(err)
	}
	size, sum, err := FileSum(p)
	if err != nil || size != int64(len(payload)) || len(sum) != 64 {
		t.Fatalf("FileSum = (%d, %q, %v)", size, sum, err)
	}
	found, err := FileContainsAny(p, []string{"not-present", secret})
	if err != nil || found[0] || !found[1] {
		t.Fatalf("FileContainsAny = (%v, %v)", found, err)
	}
	cfg := LeakConfig{
		DataDir: dir,
		Env:     map[string]string{"API_KEY": secret},
	}
	err = CheckLeak(context.Background(), nil, cfg, bundle.OutManifest{}, []bundle.OutEntry{{Path: "a.txt", File: p}})
	if !errors.Is(err, ErrBundleLeak) {
		t.Fatalf("CheckLeak(file secret) = %v，預期 ErrBundleLeak", err)
	}
	err = CheckLeak(context.Background(), nil, cfg, bundle.OutManifest{Item: bundle.OutItem{Title: dir + "/x"}}, nil)
	if !errors.Is(err, ErrBundleLeak) {
		t.Fatalf("CheckLeak(manifest path) = %v，預期 ErrBundleLeak", err)
	}
}

func FuzzSanitizeProvenance(f *testing.F) {
	for _, s := range []string{`{"a":"/x/y"}`, `{"cookie":1}`, `{"u":"http://10.1.1.1/"}`, `{"n":[[{"token":1}]]}`} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, in string) {
		out := SanitizeProvenance(json.RawMessage(in))
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("輸出不是 JSON 物件：%s", out)
		}
		var walk func(v any)
		walk = func(v any) {
			switch x := v.(type) {
			case map[string]any:
				for k, y := range x {
					if IsSecretKey(k) || (CookieKey.MatchString(k) && k != "cookies_used") {
						t.Fatalf("留下了 %q：%s", k, out)
					}
					walk(y)
				}
			case []any:
				for _, y := range x {
					walk(y)
				}
			case string:
				if strings.HasPrefix(x, "/") || WindowsPath.MatchString(x) {
					t.Fatalf("留下了路徑 %q：%s", x, out)
				}
			}
		}
		walk(m)
	})
}
