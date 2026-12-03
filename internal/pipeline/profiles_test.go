package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/store"
)

func timingCfg(mode string) map[string]any {
	return map[string]any{"timing": map[string]any{"split_timing": mode}}
}

func mustProfile(t *testing.T, r *rig, name string, cfg map[string]any) Profile {
	t.Helper()
	pf, err := r.p.CreateProfile(context.Background(), name, cfg)
	if err != nil {
		t.Fatalf("CreateProfile(%s)：%v", name, err)
	}
	return pf
}

func layersOf(t *testing.T, r *rig, itemID, stage string) Layers {
	t.Helper()
	_, raw, err := r.p.StageConfig(context.Background(), itemID, stage)
	if err != nil {
		t.Fatal(err)
	}
	var l Layers
	if err := json.Unmarshal(raw, &l); err != nil {
		t.Fatalf("layers JSON：%v（%s）", err, raw)
	}
	return l
}

func splitTimingOf(t *testing.T, r *rig, itemID, stage string) any {
	t.Helper()
	cfg, _, err := r.p.StageConfig(context.Background(), itemID, stage)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(cfg, &m); err != nil {
		t.Fatal(err)
	}
	timing, _ := m["timing"].(map[string]any)
	return timing["split_timing"]
}

// 內建的 default 與 subtitle 在 migration 種入：default 是空的一層且為預設；subtitle 為內建字幕專用方案且不可刪除。
func TestProfiles_BuiltinDefault(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	list, err := r.p.Profiles(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("Profiles = %+v, %v", list, err)
	}
	d := list[0]
	if d.Name != "default" || d.Version != 1 || !d.Builtin || !d.IsDefault || len(d.Config) != 0 {
		t.Errorf("default = %+v", d)
	}
	sub := list[1]
	if sub.Name != BuiltinSubtitleProfileName || sub.Version != 1 || !sub.Builtin || sub.IsDefault {
		t.Errorf("subtitle = %+v", sub)
	}
	if err := r.p.validateProfileConfig(ctx, sub.Config, sub.Builtin); err != nil {
		t.Errorf("內建 subtitle 處理方案未通過 schema 驗證：%v", err)
	}
	if _, wantSHA, err := profileConfigJSON(sub.Config); err != nil || sub.SHA256 != wantSHA {
		t.Errorf("內建 subtitle sha256 = %q，預期 %q（err=%v）", sub.SHA256, wantSHA, err)
	}
	// 套用 subtitle 方案並搭配全域 proofread provider/model（即使全域未開 executor）時，proofread 應啟用為 api；未設定 provider 時則略過為 not_configured。
	effConfigured, err := BuildEffective(map[string]any{
		"stages": map[string]any{
			"proofread": map[string]any{"provider": "anthropic", "model": "m"},
		},
	}, sub.Config)
	if err != nil {
		t.Fatalf("BuildEffective(global+subtitle) = %v", err)
	}
	resConfigured, err := ResolveExecutor(effConfigured, StageProofread, StageContext{SourceLang: "en"})
	if err != nil || resConfigured.Skip || resConfigured.Executor != ExecutorAPI || resConfigured.Provider != "anthropic" || resConfigured.Model != "m" {
		t.Errorf("subtitle 搭配全域 provider 時應啟用 proofread：%+v, %v", resConfigured, err)
	}
	effBare, err := BuildEffective(sub.Config)
	if err != nil {
		t.Fatalf("BuildEffective(subtitle) = %v", err)
	}
	resBare, err := ResolveExecutor(effBare, StageProofread, StageContext{SourceLang: "en"})
	if err != nil || !resBare.Skip || resBare.Reason != SkipNotConfigured || resBare.Executor != ExecutorAPI {
		t.Errorf("subtitle 未設全域 provider 時應為 api/not_configured：%+v, %v", resBare, err)
	}
	if err := r.p.DeleteProfile(ctx, BuiltinSubtitleProfileName); !errors.Is(err, ErrBuiltinProfile) {
		t.Errorf("刪除內建 subtitle = %v，預期 ErrBuiltinProfile", err)
	}
	if name, err := r.p.DefaultProfileName(ctx); err != nil || name != "default" {
		t.Errorf("DefaultProfileName = %q, %v", name, err)
	}
	if _, err := r.p.Profile(ctx, "nope"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("不存在的處理方案 = %v，預期 ErrProfileNotFound", err)
	}
}

// 建立：版本 1、存下的是這一層（不含內建預設）；名稱不合法是 path 為 name 的 422；同名是 ErrProfileExists。
func TestProfiles_Create(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	pf := mustProfile(t, r, "standard", timingCfg("forbid"))
	if pf.Version != 1 || pf.Builtin || pf.IsDefault || !reflect.DeepEqual(pf.Config, timingCfg("forbid")) || len(pf.SHA256) != 64 {
		t.Errorf("standard = %+v", pf)
	}
	if _, err := r.p.CreateProfile(ctx, "standard", nil); !errors.Is(err, ErrProfileExists) {
		t.Errorf("同名 = %v，預期 ErrProfileExists", err)
	}
	if empty, err := r.p.CreateProfile(ctx, "blank", nil); err != nil || len(empty.Config) != 0 {
		t.Errorf("config 省略視為 {}：%+v, %v", empty, err)
	}
	for _, bad := range []string{"", "Standard", "-x", "has space", "a/b", "名稱"} {
		var inv *InvalidError
		_, err := r.p.CreateProfile(ctx, bad, nil)
		if !errors.As(err, &inv) || len(inv.Fields) == 0 || inv.Fields[0].Path != "name" {
			t.Errorf("名稱 %q：err = %v，預期 path 為 name 的 InvalidError", bad, err)
		}
	}
}

// PATCH 是 RFC 7396 merge patch：物件逐欄位合併、null 刪除、陣列整個取代；每次都建立新版本（內容相同也一樣）；
// 舊版本不變（PRF-R3）。內建的 default 也可以修改。
func TestProfiles_PatchCreatesVersion(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "standard", map[string]any{
		"language": map[string]any{"targets": []any{"en", "fr"}, "fallback": []any{"groq"}},
		"timing":   map[string]any{"split_timing": "forbid"},
	})
	v2, err := r.p.PatchProfile(ctx, "standard", map[string]any{
		"language": map[string]any{"targets": []any{"ja"}, "fallback": nil},
		"timing":   map[string]any{"split_timing": "free"},
	})
	if err != nil || v2.Version != 2 {
		t.Fatalf("PatchProfile = %+v, %v", v2, err)
	}
	want := map[string]any{
		"language": map[string]any{"targets": []any{"ja"}},
		"timing":   map[string]any{"split_timing": "free"},
	}
	if !reflect.DeepEqual(v2.Config, want) {
		t.Errorf("v2 config = %v，預期 %v", v2.Config, want)
	}
	// 內容相同的 patch 仍然建立新版本。
	v3, err := r.p.PatchProfile(ctx, "standard", map[string]any{})
	if err != nil || v3.Version != 3 || !reflect.DeepEqual(v3.Config, want) || v3.SHA256 != v2.SHA256 {
		t.Errorf("空 patch = %+v, %v，預期版本 3、內容與 sha256 不變", v3, err)
	}
	versions, err := r.p.ProfileVersions(ctx, "standard")
	if err != nil || len(versions) != 3 {
		t.Fatalf("ProfileVersions = %+v, %v", versions, err)
	}
	if versions[0].Version != 1 || versions[0].Config["language"].(map[string]any)["fallback"] == nil {
		t.Errorf("v1 不該被改動：%+v", versions[0])
	}
	if got, _ := r.p.Profile(ctx, "standard"); got.Version != 3 {
		t.Errorf("目前版本 = %d，預期 3", got.Version)
	}
	if _, err := r.p.PatchProfile(ctx, "nope", map[string]any{}); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("patch 不存在的處理方案 = %v", err)
	}
	if d, err := r.p.PatchProfile(ctx, "default", timingCfg("free")); err != nil || d.Version != 2 || !d.Builtin {
		t.Errorf("內建的 default 也可以修改：%+v, %v", d, err)
	}
	if _, err := r.p.ProfileVersions(ctx, "nope"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("不存在的處理方案的版本 = %v", err)
	}
}

// 內建的 default 不能刪除（PRF-R7）；不存在的是 ErrProfileNotFound。
func TestProfiles_DeleteDefault409(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if err := r.p.DeleteProfile(ctx, "default"); !errors.Is(err, ErrBuiltinProfile) {
		t.Fatalf("刪除 default = %v，預期 ErrBuiltinProfile", err)
	}
	if _, err := r.p.Profile(ctx, "default"); err != nil {
		t.Errorf("default 應還在：%v", err)
	}
	if err := r.p.DeleteProfile(ctx, "nope"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("刪除不存在的 = %v", err)
	}
	// 就算預設處理方案改成別的，default 仍然是內建的，刪不掉。
	mustProfile(t, r, "other", nil)
	if _, err := r.p.SetDefaultProfile(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if err := r.p.DeleteProfile(ctx, "default"); !errors.Is(err, ErrBuiltinProfile) {
		t.Errorf("預設改成 other 之後刪除 default = %v，預期 ErrBuiltinProfile", err)
	}
}

// 正被設為預設的處理方案不能刪除，used_by 是 ["default_profile"]；改回別的預設之後可以刪（連同所有版本）。
func TestProfiles_DeleteCurrentDefault409UsedBy(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "standard", nil)
	if _, err := r.p.PatchProfile(ctx, "standard", timingCfg("free")); err != nil {
		t.Fatal(err)
	}
	pf, err := r.p.SetDefaultProfile(ctx, "standard")
	if err != nil || !pf.IsDefault {
		t.Fatalf("SetDefaultProfile = %+v, %v", pf, err)
	}
	if d, _ := r.p.Profile(ctx, "default"); d.IsDefault {
		t.Error("default 不再是預設")
	}
	var inUse *InUseError
	err = r.p.DeleteProfile(ctx, "standard")
	if !errors.As(err, &inUse) || inUse.Code != CodeProfileInUse || !reflect.DeepEqual(inUse.UsedBy, []string{"default_profile"}) {
		t.Fatalf("刪除預設處理方案 = %v，預期 profile_in_use、used_by=[default_profile]", err)
	}
	if _, err := r.p.Profile(ctx, "standard"); err != nil {
		t.Errorf("409 之後處理方案應還在：%v", err)
	}
	if _, err := r.p.SetDefaultProfile(ctx, "default"); err != nil {
		t.Fatal(err)
	}
	if err := r.p.DeleteProfile(ctx, "standard"); err != nil {
		t.Fatalf("不再是預設之後刪除：%v", err)
	}
	if _, err := r.p.Profile(ctx, "standard"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("刪除後 = %v", err)
	}
	if vs, err := r.st.Read().ProfileVersions(ctx, "standard"); err != nil || len(vs) != 0 {
		t.Errorf("版本應一併刪除：%+v, %v", vs, err)
	}
	if _, err := r.p.SetDefaultProfile(ctx, "standard"); !errors.Is(err, ErrProfileNotFound) {
		t.Errorf("把不存在的設為預設 = %v", err)
	}
}

// 新增時記錄實際用到的 (處理方案, 版本)；沒有指定時用預設處理方案；快照記下各層（含內嵌的處理方案內容）。
func TestIngest_RecordsProfileVersion(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "standard", timingCfg("forbid"))
	if _, err := r.p.PatchProfile(ctx, "standard", timingCfg("free")); err != nil {
		t.Fatal(err)
	}

	res, err := r.p.Ingest(ctx, IngestRequest{URL: watch, Profile: "standard"})
	if err != nil {
		t.Fatal(err)
	}
	it := res[0].Item
	if it.ProfileID != "standard" || it.ProfileVersion != 2 {
		t.Errorf("item 的處理方案 = %q v%d，預期 standard v2", it.ProfileID, it.ProfileVersion)
	}
	l := layersOf(t, r, it.ID, StageTranscript)
	if l.Profile.Name != "standard" || l.Profile.Version != 2 || l.Profile.Config["timing"] == nil || l.Channel.ID != "" {
		t.Errorf("layers = %+v", l)
	}
	if got := splitTimingOf(t, r, it.ID, StageTranscript); got != "free" {
		t.Errorf("split_timing = %v，預期 free（處理方案 v2）", got)
	}

	// 沒有指定：用預設處理方案。
	other, err := r.p.Ingest(ctx, IngestRequest{URL: "https://www.youtube.com/watch?v=def456xxxxx"})
	if err != nil {
		t.Fatal(err)
	}
	if o := other[0].Item; o.ProfileID != "default" || o.ProfileVersion != 1 {
		t.Errorf("預設處理方案 = %q v%d，預期 default v1", o.ProfileID, o.ProfileVersion)
	}
	if _, err := r.p.SetDefaultProfile(ctx, "standard"); err != nil {
		t.Fatal(err)
	}
	third, err := r.p.Ingest(ctx, IngestRequest{URL: "https://www.youtube.com/watch?v=ghi789xxxxx"})
	if err != nil {
		t.Fatal(err)
	}
	if o := third[0].Item; o.ProfileID != "standard" || o.ProfileVersion != 2 {
		t.Errorf("預設改成 standard 之後 = %q v%d", o.ProfileID, o.ProfileVersion)
	}
}

// 單次覆寫疊在處理方案之上；沒有指定處理方案時，內建 default 讓生效設定與 M1 相同。
func TestIngest_OverridesBeatProfile(t *testing.T) {
	r := newRig(t)
	mustProfile(t, r, "standard", timingCfg("forbid"))
	res, err := r.p.Ingest(context.Background(), IngestRequest{URL: watch, Profile: "standard", Overrides: timingCfg("free")})
	if err != nil {
		t.Fatal(err)
	}
	if got := splitTimingOf(t, r, res[0].Item.ID, StageNormalize); got != "free" {
		t.Errorf("split_timing = %v，預期 free（影音覆寫優先於處理方案）", got)
	}
}

// 不認識的處理方案是 422，路徑為 profile；沒有建立任何影音。
func TestIngest_UnknownProfile422Path(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	_, err := r.p.Ingest(ctx, IngestRequest{URL: watch, Profile: "nope"})
	var inv *InvalidError
	if !errors.As(err, &inv) || len(inv.Fields) != 1 || inv.Fields[0].Path != "profile" {
		t.Fatalf("err = %v，預期 path 為 profile 的 InvalidError", err)
	}
	if items, _ := r.p.Items(ctx); len(items) != 0 {
		t.Errorf("被拒絕的請求不應建立影音：%d", len(items))
	}
}

func ingestRun(t *testing.T, r *rig, profile string) store.Item {
	t.Helper()
	res, err := r.p.Ingest(context.Background(), IngestRequest{URL: watch, Profile: profile})
	if err != nil {
		t.Fatal(err)
	}
	r.run()
	return res[0].Item
}

// PRF-R3：編輯處理方案不影響已完成的影音；重新處理（不帶 profile）時才使用最新版本，並記回影音。
func TestRerun_UsesLatestProfileVersion(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.yt.info.Tracks = nil
	mustProfile(t, r, "standard", timingCfg("forbid"))
	it := ingestRun(t, r, "standard")
	oldRun := latestStage(t, r, it.ID, StageNormalize)

	if _, err := r.p.PatchProfile(ctx, "standard", timingCfg("free")); err != nil {
		t.Fatal(err)
	}
	if cur, _ := r.st.Read().ItemByID(ctx, it.ID); cur.ProfileVersion != 1 {
		t.Fatalf("PATCH 不該動到影音：profile_version = %d", cur.ProfileVersion)
	}
	if now := latestStage(t, r, it.ID, StageNormalize); now.ID != oldRun.ID || splitTimingOf(t, r, it.ID, StageNormalize) != "forbid" {
		t.Fatal("PATCH 不該動到已完成的步驟")
	}

	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.st.Read().ItemByID(ctx, it.ID)
	if cur.ProfileID != "standard" || cur.ProfileVersion != 2 {
		t.Errorf("重跑之後 = %q v%d，預期 standard v2", cur.ProfileID, cur.ProfileVersion)
	}
	if got := splitTimingOf(t, r, it.ID, StageNormalize); got != "free" {
		t.Errorf("重跑後 split_timing = %v，預期 free", got)
	}
	if l := layersOf(t, r, it.ID, StageNormalize); l.Profile.Version != 2 {
		t.Errorf("layers 的處理方案版本 = %d，預期 2", l.Profile.Version)
	}
}

// 影音記錄的處理方案被刪除之後，不帶 profile 的重跑是 422（path 為 profile），而且什麼都不寫。
func TestRerun_DeletedProfile422(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "standard", nil)
	it := ingestRun(t, r, "standard")
	if err := r.p.DeleteProfile(ctx, "standard"); err != nil {
		t.Fatal(err)
	}
	before, _ := r.st.Read().StageRunsByItem(ctx, it.ID)

	_, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize})
	var inv *InvalidError
	if !errors.As(err, &inv) || len(inv.Fields) != 1 || inv.Fields[0].Path != "profile" {
		t.Fatalf("err = %v，預期 path 為 profile 的 InvalidError", err)
	}
	if after, _ := r.st.Read().StageRunsByItem(ctx, it.ID); len(after) != len(before) {
		t.Errorf("422 之後 stage run %d → %d", len(before), len(after))
	}
	// body 指定存在的處理方案就可以重跑，而且改記那個處理方案。
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize, Profile: "default"}); err != nil {
		t.Fatalf("改用 default：%v", err)
	}
	if cur, _ := r.st.Read().ItemByID(ctx, it.ID); cur.ProfileID != "default" {
		t.Errorf("profile_id = %q，預期 default", cur.ProfileID)
	}
}

// 重跑指定 profile：改用它、記回影音，之後不帶 profile 的重跑沿用它；不存在的是 422 而且不寫入。
func TestRerun_ProfileUpdatesItem(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "mixed", timingCfg("forbid"))
	it := ingestRun(t, r, "")
	if it.ProfileID != "default" {
		t.Fatalf("新增時的處理方案 = %q", it.ProfileID)
	}

	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize, Profile: "nope"}); err == nil {
		t.Fatal("不存在的 profile 應失敗")
	} else if cur, _ := r.st.Read().ItemByID(ctx, it.ID); cur.ProfileID != "default" {
		t.Errorf("失敗的重跑不該改動影音：%q", cur.ProfileID)
	}

	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize, Profile: "mixed"}); err != nil {
		t.Fatal(err)
	}
	cur, _ := r.st.Read().ItemByID(ctx, it.ID)
	if cur.ProfileID != "mixed" || cur.ProfileVersion != 1 {
		t.Fatalf("重跑之後 = %q v%d，預期 mixed v1", cur.ProfileID, cur.ProfileVersion)
	}
	r.run()
	// 之後不帶 profile 的重跑仍用 mixed（PRM-R5：先重跑 correct，再重跑 translate 時仍是同一個處理方案）。
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate}); err != nil {
		t.Fatal(err)
	}
	if l := layersOf(t, r, it.ID, StageTranslate); l.Profile.Name != "mixed" {
		t.Errorf("沿用的處理方案 = %q，預期 mixed", l.Profile.Name)
	}
}

// 重跑層疊在影音層之上，並帶上影音目前的頻道層。
func TestRerun_RunOverridesAndChannelLayer(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.yt.info.ChannelID = "UCchan"
	if _, err := r.p.PatchChannelOverrides(ctx, "youtube:UCchan", timingCfg("forbid")); err != nil {
		t.Fatal(err)
	}
	it := ingestRun(t, r, "")
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize}); err != nil {
		t.Fatal(err)
	}
	if got := splitTimingOf(t, r, it.ID, StageNormalize); got != "forbid" {
		t.Errorf("頻道層 = %v，預期 forbid", got)
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageNormalize, Overrides: timingCfg("free")}); err != nil {
		t.Fatal(err)
	}
	l := layersOf(t, r, it.ID, StageNormalize)
	if got := splitTimingOf(t, r, it.ID, StageNormalize); got != "free" || l.Channel.ID == "" || l.Run["timing"] == nil {
		t.Errorf("split_timing = %v、layers = %+v，預期重跑層優先、仍有頻道層", got, l)
	}
}

// D13：used_by 依序是處理方案名稱（字母排序、只看目前版本）、settings、channel:<platform>:<external_id>。
func TestPromptUsers_ProfilesSettingsChannels(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	stage := func(prompt string) map[string]any {
		// executor 寫 agent：處理方案中寫出來的 api 步驟必須有 provider 與 model（PRF-R5）。
		return map[string]any{"stages": map[string]any{"correct": map[string]any{"executor": "agent", "prompt": prompt}}}
	}
	mustProfile(t, r, "zeta", stage("my-correct@2"))
	mustProfile(t, r, "alpha", stage("my-correct"))
	mustProfile(t, r, "unrelated", stage("other"))
	mustProfile(t, r, "was-using", stage("my-correct@default"))
	// 只看目前版本：改成引用別的之後就不算。
	if _, err := r.p.PatchProfile(ctx, "was-using", stage("other")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.SetSettings(ctx, "stages", stage("my-correct@default")["stages"].(map[string]any)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.PatchChannelOverrides(ctx, "youtube:UC1", stage("my-correct")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.PatchChannelOverrides(ctx, "bilibili:100", stage("other")); err != nil {
		t.Fatal(err)
	}

	got, err := r.p.PromptUsers(ctx, "my-correct")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alpha", "zeta", "settings", "channel:youtube:UC1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("used_by = %v，預期 %v", got, want)
	}
	if none, err := r.p.PromptUsers(ctx, "nobody"); err != nil || len(none) != 0 {
		t.Errorf("沒人引用 = %v, %v", none, err)
	}
}

// stagePrompt 是只在 stages.<stage>.prompt 引用 prompt 的覆寫（executor 寫 agent，不需要 provider）。
func stagePrompt(stage, ref string) json.RawMessage {
	return json.RawMessage(`{"stages":{"` + stage + `":{"executor":"agent","prompt":"` + ref + `"}}}`)
}

// addItem 直接新增一部影音（帶影音層的覆寫）；每次新增前推進時鐘，建立順序才固定。
func addItem(t *testing.T, r *rig, ext string, part int, overrides json.RawMessage) store.Item {
	t.Helper()
	r.clk.Advance(time.Second)
	platform := "youtube"
	if part > 0 {
		platform = "bilibili"
	}
	it, _, err := r.st.Write().InsertItemIfAbsent(context.Background(), store.NewItem{
		Platform: platform, ExternalID: ext, Part: part, URL: "https://example.test/" + ext, Overrides: overrides,
	})
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// P7：used_by 也涵蓋影音層的覆寫（items.overrides_json），排在處理方案、settings、頻道之後，格式 item:<影音代號>。
// 只有 stages.<s>.prompt 真的引用才算：id 只是子字串、出現在別的欄位、引用別的 prompt 都不算；垃圾桶中的影音也算。
func TestPromptUsers_ItemOverrides(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	mustProfile(t, r, "alpha", map[string]any{"stages": map[string]any{"correct": map[string]any{"executor": "agent", "prompt": "my-correct"}}})
	if _, err := r.p.PatchChannelOverrides(ctx, "youtube:UC1", map[string]any{"stages": map[string]any{"correct": map[string]any{"executor": "agent", "prompt": "my-correct"}}}); err != nil {
		t.Fatal(err)
	}

	addItem(t, r, "VID_A_000001", 0, stagePrompt("correct", "my-correct@2"))
	addItem(t, r, "VID_B_000001", 3, stagePrompt("translate", "my-correct"))
	addItem(t, r, "VID_C_000001", 0, stagePrompt("correct", "other"))
	// 同樣含有 "prompt" 鍵與 id 字串，但 id 只是別的 prompt 的前綴／出現在別的欄位：SQL 篩得進來，解析後必須排除。
	addItem(t, r, "VID_D_000001", 0, stagePrompt("correct", "my-correct-2"))
	addItem(t, r, "VID_E_000001", 0, json.RawMessage(`{"glossary":["my-correct"],"stages":{"correct":{"executor":"agent","prompt":"other"}}}`))
	addItem(t, r, "VID_F_000001", 0, nil)
	trashed := addItem(t, r, "VID_G_000001", 0, stagePrompt("segment", "my-correct@default"))
	if _, _, err := r.st.Write().TrashItem(ctx, trashed.ID); err != nil {
		t.Fatal(err)
	}

	got, err := r.p.PromptUsers(ctx, "my-correct")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"alpha", "channel:youtube:UC1", "item:yt:VID_A_000001", "item:bili:VID_B_000001/p3", "item:yt:VID_G_000001"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("used_by = %v，預期 %v", got, want)
	}
	if none, err := r.p.PromptUsers(ctx, "my-correct-3"); err != nil || len(none) != 0 {
		t.Errorf("沒人引用 = %v, %v", none, err)
	}
}

// 影音太多時最多列 maxPromptUserItems 個，多出的以一筆帶總數的訊息截斷，不把整個媒體庫塞進錯誤訊息。
func TestPromptUsers_ItemsTruncated(t *testing.T) {
	r := newRig(t)
	for i := range maxPromptUserItems + 5 {
		addItem(t, r, fmt.Sprintf("V%05d", i), 0, stagePrompt("correct", "my-correct"))
	}
	got, err := r.p.PromptUsers(context.Background(), "my-correct")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != maxPromptUserItems+1 {
		t.Fatalf("used_by 有 %d 筆，預期 %d：%v", len(got), maxPromptUserItems+1, got)
	}
	if got[0] != "item:yt:V00000" || got[maxPromptUserItems-1] != fmt.Sprintf("item:yt:V%05d", maxPromptUserItems-1) {
		t.Errorf("前 %d 筆要依建立順序：%v", maxPromptUserItems, got[:maxPromptUserItems])
	}
	if last := got[len(got)-1]; last != "…（另有 5 個影音）" {
		t.Errorf("截斷訊息 = %q", last)
	}
}

// PromptUsersIn 在給定的 Repo 上掃描：交易內尚未 commit 的引用（設定、頻道、影音）都看得到，唯讀連線看不到。
// 這是「檢查與刪除在同一個交易」的前提：交易內讀的必須是交易自己的資料。
func TestPromptUsersIn_SeesUncommittedWritesInTx(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	chID, err := r.st.Write().UpsertChannel(ctx, store.Channel{Platform: "youtube", ExternalID: "UC9", Title: "c"})
	if err != nil {
		t.Fatal(err)
	}
	boom := errors.New("rollback")
	err = r.st.Tx(ctx, func(tx *store.Repo) error {
		if err := tx.SetSetting(ctx, settingKey("stages"), `{"correct":{"executor":"agent","prompt":"my-correct"}}`); err != nil {
			return err
		}
		if err := tx.SetChannelOverrides(ctx, chID, string(stagePrompt("correct", "my-correct"))); err != nil {
			return err
		}
		if _, _, err := tx.InsertItemIfAbsent(ctx, store.NewItem{
			Platform: "youtube", ExternalID: "VID_H_000001", URL: "u", Overrides: stagePrompt("correct", "my-correct"),
		}); err != nil {
			return err
		}
		in, err := r.p.PromptUsersIn(ctx, tx, "my-correct")
		if err != nil {
			return err
		}
		if want := []string{"settings", "channel:youtube:UC9", "item:yt:VID_H_000001"}; !reflect.DeepEqual(in, want) {
			t.Errorf("交易內的 used_by = %v，預期 %v", in, want)
		}
		if out, err := r.p.PromptUsers(ctx, "my-correct"); err != nil || len(out) != 0 {
			t.Errorf("交易外（唯讀連線）不該看到尚未 commit 的引用：%v, %v", out, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

// 可以 PUT 的全域區段是 D16 列出的那些；timing 存入後讀得回來，而且併進新影音的生效設定；沒有的區段仍是 501。
func TestSettings_TimingSection(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if got, err := r.p.GetSettings(ctx, "timing"); err != nil || len(got) != 0 {
		t.Fatalf("沒存過的 timing = %v, %v，預期 {}", got, err)
	}
	got, err := r.p.SetSettings(ctx, "timing", map[string]any{"split_timing": "forbid"})
	if err != nil || got["split_timing"] != "forbid" {
		t.Fatalf("SetSettings = %v, %v", got, err)
	}
	if back, err := r.p.GetSettings(ctx, "timing"); err != nil || !reflect.DeepEqual(back, got) {
		t.Errorf("GetSettings = %v, %v", back, err)
	}
	for _, section := range globalSections {
		if _, err := r.p.GetSettings(ctx, section); err != nil {
			t.Errorf("GetSettings(%s)：%v", section, err)
		}
	}
	// stages 有內建預設（executor 與 prompt），讀得到。
	if st, _ := r.p.GetSettings(ctx, "stages"); st["correct"] == nil {
		t.Errorf("stages 應含內建預設：%v", st)
	}
	var ni *NotImplementedError
	for _, section := range []string{"outputs", "glossary", "budget"} {
		if _, err := r.p.SetSettings(ctx, section, map[string]any{}); !errors.As(err, &ni) {
			t.Errorf("SetSettings(%s) = %v，預期 *NotImplementedError", section, err)
		}
	}

	res, err := r.p.Ingest(ctx, IngestRequest{URL: watch})
	if err != nil {
		t.Fatal(err)
	}
	if got := splitTimingOf(t, r, res[0].Item.ID, StageTranscript); got != "forbid" {
		t.Errorf("新影音的 split_timing = %v，預期 forbid（全域）", got)
	}
	if l := layersOf(t, r, res[0].Item.ID, StageTranscript); l.Global["timing"] == nil {
		t.Errorf("layers.global 應記下 timing：%+v", l.Global)
	}
}
