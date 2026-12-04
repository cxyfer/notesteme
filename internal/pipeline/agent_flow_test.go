package pipeline

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/cost"
	"github.com/cxyfer/notesteme/internal/llm"
	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/source/youtube"
	"github.com/cxyfer/notesteme/internal/store"
	"github.com/cxyfer/notesteme/internal/subtitle"
)

// newAgentFlowRig 建立 correct 走 agent 的 rig：4 句的 segmented、每句一個 chunk，所以有 4 個 Agent 任務。
// agent 是處理方案的 agent 區段（nil 用預設）；stage 覆寫 stages.correct（nil 用 agent＋anthropic／m）。
func newAgentFlowRig(t *testing.T, agent, stage map[string]any) (*rig, store.Item, *chunkLLM) {
	t.Helper()
	fake := &chunkLLM{}
	r, it := newLLMRigCap(t, fake, 1)
	if stage == nil {
		stage = map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "correct-default"}
	}
	over := map[string]any{"stages": map[string]any{"correct": stage}}
	if agent != nil {
		over["agent"] = agent
	}
	if _, err := r.p.Rerun(context.Background(), it.ID, RerunRequest{From: StageCorrect, Until: StageCorrect, Overrides: over}); err != nil {
		t.Fatalf("Rerun：%v", err)
	}
	r.run()
	if st := latestStage(t, r, it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("correct = %+v，預期 awaiting_agent", st)
	}
	return r, it, fake
}

// newAgentNoProviderRig 是 correct 走 agent、處理方案沒有設定 provider 與 model 的 rig（影音只有一個 chunk）。
func newAgentNoProviderRig(t *testing.T, agent map[string]any) (*rig, store.Item) {
	t.Helper()
	r := newAgentRig(t)
	r.yt.info.Tracks = []youtube.Track{{Lang: "en", Kind: "manual"}}
	over := agentCorrect()
	if agent != nil {
		over["agent"] = agent
	}
	it := r.ingest(watch, over, "")
	r.run()
	if st := latestStage(t, r, it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("correct = %+v，預期 awaiting_agent", st)
	}
	return r, it
}

// kindPrompts 是 PromptResolver 的替身：prompt 的類型取自引用的前綴（translate-default 是 translate）。
type kindPrompts struct{}

func (kindPrompts) ResolvePrompt(_ context.Context, ref string) (ResolvedPrompt, error) {
	id, _ := splitPromptRef(ref)
	kind, _, _ := strings.Cut(id, "-")
	return ResolvedPrompt{ID: id, Kind: kind, Version: 1, SHA256: "sha-" + id, Body: "照做。"}, nil
}

func claim(t *testing.T, r *rig, agent string, max int) []AgentTask {
	t.Helper()
	got, err := r.p.ClaimAgentTasks(context.Background(), agent, []string{StageCorrect}, max)
	if err != nil {
		t.Fatalf("ClaimAgentTasks(%s)：%v", agent, err)
	}
	return got
}

// echoOutput 是一對一照抄的輸出（每句加上 "!"，和 chunkLLM 的 echo 相同）；drop 為 true 時少一句。
func echoOutput(at AgentTask, drop bool) json.RawMessage {
	cues := make([]llm.Cue, 0, len(at.Cues))
	for _, c := range at.Cues {
		cues = append(cues, llm.Cue{I: c.I, Text: c.Text + "!"})
	}
	if drop {
		cues = cues[:len(cues)-1]
	}
	b, _ := json.Marshal(map[string]any{"cues": cues})
	return b
}

func agentErr(t *testing.T, err error, code string) *AgentError {
	t.Helper()
	var ae *AgentError
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("錯誤 = %v，預期 %s", err, code)
	}
	return ae
}

func taskByID(t *testing.T, r *rig, id string) store.Task {
	t.Helper()
	tk, err := r.st.Read().Task(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return tk
}

// AGT-R2：任務附帶完成它需要的上下文；prompt 與 API executor 送給 provider 的相同（固定前綴加資料區塊），
// output_schema 是步驟的 schema；lease_until 是領取時間加上 agent.lease。
func TestAgentClaimCarriesFullContext(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, map[string]any{"lease": "7m"}, nil)
	got := claim(t, r, "a1", 1)
	if len(got) != 1 {
		t.Fatalf("領取 %d 個，預期 1", len(got))
	}
	at := got[0]
	if at.Chunk != 1 || at.Chunks != 4 || len(at.Cues) != 1 || at.Cues[0].Text != "alpha" || at.Kind != StageCorrect {
		t.Errorf("任務 = %+v", at)
	}
	if !at.LeaseUntil.Equal(r.clk.Now().Add(7 * time.Minute)) {
		t.Errorf("lease_until = %v，預期現在加 7 分鐘", at.LeaseUntil)
	}
	if !strings.Contains(at.Prompt.System, llm.GuardInstruction) || !strings.Contains(at.Prompt.User, llm.MetadataOpen) ||
		!strings.Contains(at.Prompt.User, llm.DataOpen) || !strings.Contains(at.Prompt.User, `"text":"alpha"`) {
		t.Errorf("prompt = %+v", at.Prompt)
	}
	if at.OutputSchema["type"] != "object" {
		t.Errorf("output_schema = %v", at.OutputSchema)
	}
	if tk := taskByID(t, r, at.TaskID); tk.State != store.TaskLeased || tk.LeaseOwner != "a1" || tk.Attempts != 1 {
		t.Errorf("任務 = %+v", tk)
	}
	if st := latestStage(t, r, at.ItemID, StageCorrect); st.Status != store.StatusRunning {
		t.Errorf("領取之後 correct = %s，預期 running", st.Status)
	}
}

// AGT-R3：多個 Agent 同時領取，同一個任務只會被一個 Agent 拿到，全部任務都被領走。
func TestAgentClaimIsAtomic(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, nil, nil)
	var (
		mu   sync.Mutex
		seen = map[string]string{}
		wg   sync.WaitGroup
		errs []error
	)
	for i := range 8 {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			got, err := r.p.ClaimAgentTasks(context.Background(), name, nil, 4)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errs = append(errs, err)
				return
			}
			for _, at := range got {
				if other, dup := seen[at.TaskID]; dup {
					errs = append(errs, fmt.Errorf("任務 %s 同時被 %s 與 %s 領取", at.TaskID, other, name))
				}
				seen[at.TaskID] = name
			}
		}(fmt.Sprintf("agent-%d", i))
	}
	wg.Wait()
	if len(errs) > 0 {
		t.Fatal(errors.Join(errs...))
	}
	if len(seen) != 4 {
		t.Errorf("領走 %d 個任務，預期 4 個全部", len(seen))
	}
}

// AGT-R2：一次最多 max_claims 個；一個 Agent 持有的加上這次領取的不超過 llm 類別的上限；暫停時（上限 0）不發出任務。
func TestAgentClaimLimits(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, nil, nil)
	limit := 3
	r.p.SetAgentLimit(func(string) int { return limit })
	if got := claim(t, r, "a1", 10); len(got) != 3 {
		t.Fatalf("第一次領取 %d 個，預期 3（llm 上限）", len(got))
	}
	if got := claim(t, r, "a1", 10); len(got) != 0 {
		t.Errorf("已持有 3 個時再領到 %d 個，預期 0", len(got))
	}
	if got := claim(t, r, "a2", 10); len(got) != 1 {
		t.Errorf("另一個 Agent 領到 %d 個，預期剩下的 1 個", len(got))
	}

	r2, _, _ := newAgentFlowRig(t, nil, nil)
	r2.p.SetAgentLimit(func(string) int { return 0 })
	if got := claim(t, r2, "a1", 10); len(got) != 0 {
		t.Errorf("暫停時領到 %d 個，預期 0", len(got))
	}
	if _, err := r2.p.ClaimAgentTasks(context.Background(), "a1", []string{StageFrames}, 1); err == nil {
		t.Error("領取 frames 應回錯誤（不支援 agent）")
	}
}

// AGT-R5、R10：提交走和 API 相同的驗證；所有 chunk 都完成後 assemble，產出的來源紀錄標成 agent、
// 模型沒有驗證；Agent 的結果不進步驟層與 chunk 層的快取，之後同設定的 api 重跑會真的呼叫 provider。
func TestAgentSubmitCompletesStageWithAgentProvenance(t *testing.T) {
	r, it, fake := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	tasks := claim(t, r, "claude-code", 10)
	if len(tasks) != 4 {
		t.Fatalf("領取 %d 個", len(tasks))
	}
	for _, at := range tasks {
		if err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, false), ModelReported: "m-rep\x1b"}); err != nil {
			t.Fatalf("提交 chunk %d：%v", at.Chunk, err)
		}
		if tk := taskByID(t, r, at.TaskID); tk.State != store.TaskDone {
			t.Errorf("任務 = %+v，預期 done", tk)
		}
	}
	r.run()
	st := latestStage(t, r, it.ID, StageCorrect)
	if st.Status != store.StatusDone || st.CacheKey != "" {
		t.Fatalf("correct = %+v，預期 done、沒有步驟層的快取鍵", st)
	}
	art, err := r.st.Read().Artifact(ctx, st.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	var prov map[string]any
	if err := json.Unmarshal(art.Provenance, &prov); err != nil {
		t.Fatal(err)
	}
	if prov["executor"] != "agent" || prov["agent"] != "claude-code" || prov["model_reported"] != "m-rep" || prov["model_verified"] != false {
		t.Errorf("來源紀錄 = %v", prov)
	}
	if _, ok := prov["provider"]; ok {
		t.Errorf("沒有呼叫 provider，來源紀錄不應有 provider：%v", prov)
	}
	if n := fake.callCount(); n != 0 {
		t.Errorf("provider 被呼叫 %d 次", n)
	}
	// 同設定改用 api 重跑：Agent 的結果不重用。
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageCorrect, Until: StageCorrect, Overrides: map[string]any{
		"stages": map[string]any{"correct": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "correct-default"}},
	}}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if n := fake.callCount(); n != 4 {
		t.Errorf("api 重跑呼叫 provider %d 次，預期 4（不重用 Agent 的 chunk）", n)
	}
}

// AGT-R5、R6：驗證失敗回傳原因、租約保留；同一份租約連續 3 次失敗放回佇列（計入 attempts），步驟回到 awaiting_agent。
func TestAgentValidationFailuresRequeue(t *testing.T) {
	r, it, _ := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	at := claim(t, r, "a1", 1)[0]
	for i := 1; i <= 2; i++ {
		err := r.p.SubmitAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, true)})
		ae := agentErr(t, err, AgentCodeValidationFailed)
		if ae.Reason != llm.ReasonCueCount || ae.Returned || !strings.HasPrefix(ae.Message, "cue_count") {
			t.Errorf("第 %d 次：%+v", i, ae)
		}
		if tk := taskByID(t, r, at.TaskID); tk.State != store.TaskLeased || tk.LeaseToken != at.LeaseToken || tk.AgentFailures != i {
			t.Errorf("第 %d 次之後任務 = %+v，預期租約保留", i, tk)
		}
	}
	err := r.p.SubmitAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, true)})
	if ae := agentErr(t, err, AgentCodeValidationFailed); !ae.Returned {
		t.Errorf("第 3 次：%+v，預期放回佇列", ae)
	}
	tk := taskByID(t, r, at.TaskID)
	if tk.State != store.TaskPending || tk.Executor != ExecutorAgent || tk.Attempts != 1 || tk.ReleaseReason != releaseValidationFailed || tk.AgentFailures != 0 {
		t.Errorf("任務 = %+v，預期 pending、attempts 1", tk)
	}
	if st := latestStage(t, r, it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Errorf("correct = %s，預期 awaiting_agent", st.Status)
	}
	// 放回之後，舊的 token 不能再提交。
	err = r.p.SubmitAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, false)})
	agentErr(t, err, AgentCodeLeaseExpired)
	// 重新領取時失敗次數重新計算。
	again := claim(t, r, "a2", 1)
	if len(again) != 1 || again[0].TaskID != at.TaskID {
		t.Fatalf("重新領取 = %+v", again)
	}
	err = r.p.SubmitAgentTask(ctx, "a2", at.TaskID, again[0].LeaseToken, AgentSubmission{Output: echoOutput(at, true)})
	if ae := agentErr(t, err, AgentCodeValidationFailed); ae.Returned {
		t.Error("重新領取後的第一次失敗不應放回")
	}
}

// AGT-R6：on_validation_failure: fallback_api 時，連續失敗的任務改用 API executor。
func TestAgentValidationFailuresFallBackToAPI(t *testing.T) {
	r, _, fake := newAgentFlowRig(t, map[string]any{"on_validation_failure": "fallback_api"}, nil)
	ctx := context.Background()
	at := claim(t, r, "a1", 1)[0]
	for range AgentMaxValidationFailures {
		_ = r.p.SubmitAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, true)})
	}
	if tk := taskByID(t, r, at.TaskID); tk.Executor != queue.ExecutorBuiltin || tk.State != store.TaskPending {
		t.Fatalf("任務 = %+v，預期交給內建 worker", tk)
	}
	r.run()
	if n := fake.callCount(); n != 1 {
		t.Errorf("provider 被呼叫 %d 次，預期 1（只有那個 chunk）", n)
	}
}

// AGT-R8：release_task 立即放回、記錄原因、不計入 attempts。
func TestAgentReleaseDoesNotCountAttempt(t *testing.T) {
	r, it, _ := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	at := claim(t, r, "a1", 1)[0]
	if err := r.p.ReleaseAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, "out of context window\n"); err != nil {
		t.Fatal(err)
	}
	tk := taskByID(t, r, at.TaskID)
	if tk.State != store.TaskPending || tk.Attempts != 0 || tk.ReleaseReason != "out of context window" || tk.LeaseToken != "" {
		t.Errorf("任務 = %+v", tk)
	}
	if tk.DeadlineAt == nil || !tk.DeadlineAt.Equal(r.clk.Now().Add(DefaultAgentTimeout)) {
		t.Errorf("領取期限 = %v，預期從現在重新計算", tk.DeadlineAt)
	}
	if st := latestStage(t, r, it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Errorf("correct = %s", st.Status)
	}
	// 別的 Agent 的 token 不能放回。
	again := claim(t, r, "a2", 1)[0]
	err := r.p.ReleaseAgentTask(ctx, "a1", again.TaskID, again.LeaseToken, "")
	agentErr(t, err, AgentCodeLeaseExpired)
}

// AGT-R4、R7：租約到期後不能提交；sweeper 把任務放回佇列並計入 attempts；被重新領取後舊 token 失效。
// 延長租約從現在起算一個租約期間。
func TestAgentLeaseExpiryAndExtend(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	tasks := claim(t, r, "a1", 2)
	keep, lose := tasks[0], tasks[1]
	r.clk.Advance(8 * time.Minute)
	until, err := r.p.ExtendAgentLease(ctx, "a1", keep.TaskID, keep.LeaseToken)
	if err != nil || !until.Equal(r.clk.Now().Add(DefaultAgentLease)) {
		t.Fatalf("ExtendAgentLease = %v, %v", until, err)
	}
	r.clk.Advance(3 * time.Minute)
	// 到期但 sweeper 還沒執行：一樣不能提交，也不能延長。
	agentErr(t, r.p.SubmitAgentTask(ctx, "a1", lose.TaskID, lose.LeaseToken, AgentSubmission{Output: echoOutput(lose, false)}), AgentCodeLeaseExpired)
	if _, err := r.p.ExtendAgentLease(ctx, "a1", lose.TaskID, lose.LeaseToken); err == nil {
		t.Error("到期的租約不應能延長")
	}
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if tk := taskByID(t, r, lose.TaskID); tk.State != store.TaskPending || tk.Attempts != 1 || tk.ReleaseReason != releaseLeaseExpired {
		t.Errorf("到期的任務 = %+v，預期 pending、attempts 1", tk)
	}
	if tk := taskByID(t, r, keep.TaskID); tk.State != store.TaskLeased || tk.LeaseToken != keep.LeaseToken {
		t.Errorf("延長過的任務 = %+v，預期仍被領取", tk)
	}
	other := claim(t, r, "a2", 10)
	var re AgentTask
	for _, at := range other {
		if at.TaskID == lose.TaskID {
			re = at
		}
	}
	if re.TaskID == "" {
		t.Fatalf("a2 沒有領到放回的任務：%+v", other)
	}
	if tk := taskByID(t, r, lose.TaskID); tk.Attempts != 2 {
		t.Errorf("重新領取後 attempts = %d，預期 2", tk.Attempts)
	}
	agentErr(t, r.p.SubmitAgentTask(ctx, "a1", lose.TaskID, lose.LeaseToken, AgentSubmission{Output: echoOutput(lose, false)}), AgentCodeLeaseExpired)
	if err := r.p.SubmitAgentTask(ctx, "a2", re.TaskID, re.LeaseToken, AgentSubmission{Output: echoOutput(re, false)}); err != nil {
		t.Errorf("新的持有者提交：%v", err)
	}
}

// AGT-R7：同一個 Agent 在租約到期後重新領取同一個任務，舊的 token 一樣不能提交、延長或放回。
func TestAgentOldTokenOfSameAgentIsRejected(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	old := claim(t, r, "a1", 1)[0]
	r.clk.Advance(11 * time.Minute)
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	again := claim(t, r, "a1", 1)
	if len(again) != 1 || again[0].TaskID != old.TaskID || again[0].LeaseToken == old.LeaseToken {
		t.Fatalf("重新領取 = %+v", again)
	}
	agentErr(t, r.p.SubmitAgentTask(ctx, "a1", old.TaskID, old.LeaseToken, AgentSubmission{Output: echoOutput(old, false)}), AgentCodeLeaseExpired)
	if _, err := r.p.ExtendAgentLease(ctx, "a1", old.TaskID, old.LeaseToken); err == nil {
		t.Error("舊 token 不應能延長")
	}
	agentErr(t, r.p.ReleaseAgentTask(ctx, "a1", old.TaskID, old.LeaseToken, ""), AgentCodeLeaseExpired)
	if tk := taskByID(t, r, old.TaskID); tk.State != store.TaskLeased || tk.LeaseToken != again[0].LeaseToken {
		t.Errorf("任務 = %+v，預期仍以新的 token 被領取", tk)
	}
	if err := r.p.SubmitAgentTask(ctx, "a1", old.TaskID, again[0].LeaseToken, AgentSubmission{Output: echoOutput(old, false)}); err != nil {
		t.Errorf("新的 token 提交：%v", err)
	}
}

// 重跑取代了 Agent 步驟時，舊 stage run 中被領取的任務一併結束：舊 token 回 lease_expired，到期後也不會被放回佇列。
func TestRerunEndsLeasedAgentTasks(t *testing.T) {
	r, it, _ := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	old := claim(t, r, "a1", 1)[0]
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageCorrect, Until: StageCorrect}); err != nil {
		t.Fatal(err)
	}
	if tk := taskByID(t, r, old.TaskID); tk.State != store.TaskFailed || tk.LeaseToken != "" {
		t.Errorf("舊任務 = %+v，預期 failed、租約清除", tk)
	}
	agentErr(t, r.p.SubmitAgentTask(ctx, "a1", old.TaskID, old.LeaseToken, AgentSubmission{Output: echoOutput(old, false)}), AgentCodeLeaseExpired)
	r.clk.Advance(11 * time.Minute)
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if tk := taskByID(t, r, old.TaskID); tk.State != store.TaskFailed {
		t.Errorf("sweeper 之後舊任務 = %+v，不應回到佇列", tk)
	}
}

// PIPE-R11 與 AGT-R4：重新啟動時放回別的 worker 留下的租約，但不動 Agent 的租約（它屬於 Agent，不是 worker）。
func TestRecoverStaleKeepsAgentLeases(t *testing.T) {
	r, _, _ := newAgentFlowRig(t, nil, nil)
	at := claim(t, r, "a1", 1)[0]
	if _, err := queue.New(r.st, r.clk, "w2").RecoverStale(context.Background()); err != nil {
		t.Fatal(err)
	}
	if tk := taskByID(t, r, at.TaskID); tk.State != store.TaskLeased || tk.LeaseToken != at.LeaseToken || tk.Attempts != 1 {
		t.Errorf("Agent 任務 = %+v，預期仍被 a1 領取", tk)
	}
}

// AGT-R9：超過 agent.timeout 沒有被領取時，預設改用 API executor 完成。
func TestAgentTimeoutFallsBackToAPI(t *testing.T) {
	r, it, fake := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	r.clk.Advance(23 * time.Hour)
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	if st := latestStage(t, r, it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("23 小時時 correct = %s，預期仍在等待", st.Status)
	}
	r.clk.Advance(2 * time.Hour)
	if at, ok, err := r.p.AgentSweeper().NextAt(ctx); err != nil || !ok || at.After(r.clk.Now()) {
		t.Errorf("NextAt = %v, %v, %v，預期已到期", at, ok, err)
	}
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	r.run()
	st := latestStage(t, r, it.ID, StageCorrect)
	if st.Status != store.StatusDone || st.Executor != ExecutorAgent || fake.callCount() != 4 {
		t.Fatalf("correct = %+v，provider 呼叫 %d 次", st, fake.callCount())
	}
	art, _ := r.st.Read().Artifact(ctx, st.ArtifactID)
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != "api" || prov["provider"] != "anthropic" {
		t.Errorf("來源紀錄 = %v", prov)
	}
}

// AGT-R9：on_timeout: notify，或 fallback_api 但沒有設定 provider 與 model 時，步驟 blocked 並提供「改用 API 處理」；只通知一次。
func TestAgentTimeoutNotifies(t *testing.T) {
	for name, c := range map[string]struct{ agent, stage map[string]any }{
		"notify":                 {agent: map[string]any{"on_timeout": "notify", "timeout": "2h"}},
		"沒有 provider 的 fallback": {agent: map[string]any{"timeout": "2h"}, stage: map[string]any{}},
	} {
		t.Run(name, func(t *testing.T) {
			var (
				r    *rig
				it   store.Item
				fake = &chunkLLM{}
			)
			if c.stage != nil {
				r, it = newAgentNoProviderRig(t, c.agent)
			} else {
				r, it, fake = newAgentFlowRig(t, c.agent, nil)
			}
			ctx := context.Background()
			r.clk.Advance(3 * time.Hour)
			if err := r.p.AgentSweeper().Run(ctx); err != nil {
				t.Fatal(err)
			}
			r.run()
			st := latestStage(t, r, it.ID, StageCorrect)
			if st.Status != store.StatusBlocked || st.BlockReason != "needs_action" || st.Message != "這個任務等待 Agent 超過 2 小時。" ||
				len(st.Actions) != 1 || st.Actions[0] != ActionSwitchToAPI {
				t.Fatalf("correct = %+v", st)
			}
			if fake.callCount() != 0 {
				t.Error("不應呼叫 provider")
			}
			if _, ok, _ := r.p.AgentSweeper().NextAt(ctx); ok {
				t.Error("通知之後不應再有期限")
			}
			// 仍可以被 Agent 領取（晚到的 Agent 可以接手）。
			if got := claim(t, r, "a1", 1); len(got) != 1 {
				t.Errorf("blocked 之後領到 %d 個", len(got))
			}
		})
	}
}

// AGT-R11：改用 API 執行時，等待中與已被領取的任務都交給內建 worker，原租約立即失效。
func TestSwitchStageExecutor(t *testing.T) {
	r, it, fake := newAgentFlowRig(t, nil, nil)
	ctx := context.Background()
	at := claim(t, r, "a1", 1)[0]
	res, err := r.p.SwitchStageExecutor(ctx, it.ID, StageCorrect, ExecutorAPI)
	if err != nil || len(res.Tasks) != 4 {
		t.Fatalf("SwitchStageExecutor = %+v, %v", res, err)
	}
	agentErr(t, r.p.SubmitAgentTask(ctx, "a1", at.TaskID, at.LeaseToken, AgentSubmission{Output: echoOutput(at, false)}), AgentCodeLeaseExpired)
	r.run()
	st := latestStage(t, r, it.ID, StageCorrect)
	if st.Status != store.StatusDone || st.Executor != ExecutorAgent || fake.callCount() != 4 {
		t.Fatalf("correct = %+v，provider 呼叫 %d 次", st, fake.callCount())
	}
	art, _ := r.st.Read().Artifact(ctx, st.ArtifactID)
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != ExecutorAPI {
		t.Errorf("來源紀錄應為 api：%v", prov)
	}
	if _, err := r.p.SwitchStageExecutor(ctx, it.ID, StageCorrect, ExecutorAPI); !errors.Is(err, ErrNoAgentTasks) {
		t.Errorf("完成後再切換 = %v，預期 ErrNoAgentTasks", err)
	}
}

// AGT-R11：沒有 provider 與 model 時不能改用 API；單一任務也可以切換。
func TestSwitchTaskExecutor(t *testing.T) {
	r, it := newAgentNoProviderRig(t, nil)
	ctx := context.Background()
	if _, err := r.p.SwitchStageExecutor(ctx, it.ID, StageCorrect, ExecutorAPI); !errors.Is(err, ErrNoAPIConfigured) {
		t.Errorf("沒有 provider 時 = %v", err)
	}
	r2, _, fake := newAgentFlowRig(t, nil, nil)
	at := claim(t, r2, "a1", 1)[0]
	if _, err := r2.p.SwitchTaskExecutor(ctx, at.TaskID, ExecutorAPI); err != nil {
		t.Fatal(err)
	}
	if tk := taskByID(t, r2, at.TaskID); tk.Executor != queue.ExecutorBuiltin || tk.LeaseToken != "" {
		t.Errorf("任務 = %+v", tk)
	}
	r2.run()
	if fake.callCount() != 1 {
		t.Errorf("provider 呼叫 %d 次，預期 1", fake.callCount())
	}
}

// seedSummaryArtifact 為測試建立上游 summary 產出，供 translate 與 proofread 注入 <video_metadata>。
func seedSummaryArtifact(t *testing.T, r *rig, itemID, text string, points []string) {
	t.Helper()
	ctx := context.Background()
	b, err := json.Marshal(Summary{Language: "en", Text: text, KeyPoints: points})
	if err != nil {
		t.Fatal(err)
	}
	art, err := r.p.newSummaryArtifact(itemID, b, nil, json.RawMessage(`{"stage":"summary"}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.st.Tx(ctx, func(tx *store.Repo) error {
		inserted, err := tx.InsertArtifact(ctx, *art)
		if err != nil {
			return err
		}
		runs, err := tx.StageRunsByItem(ctx, itemID)
		if err != nil {
			return err
		}
		if sr, ok := latestRuns(runs)[StageSummary]; ok {
			if err := tx.SetStageResult(ctx, sr.ID, store.StageResult{Executor: ExecutorAPI, ArtifactID: inserted.ID, ImplVersion: 1}); err != nil {
				return err
			}
			return tx.SetStageState(ctx, sr.ID, store.StageState{Status: store.StatusDone})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// translate 與 proofread 的 agent：支援句群切分、reflect、詞彙表、上游摘要、OpenCC 混用、驗證退回與快取隔離。
func TestTranslateAgentFlow(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	// 來源是 zh-Hant、1-2 句組成句群、第 3 句單句（共 2 個翻譯單位）：zh-Hans 走 OpenCC，ja 走 Agent。
	r, it := newTrnRig(t, fake, nil,
		"我們改用 Prompt Caching 的原因是",
		"舊的佇列跟不上速度。",
		"這讓整體變得快多了。",
	)
	seedVariant(t, r, it, subtitle.VariantCorrected, "zh-Hant",
		"我們改用 Prompt Caching 的原因是",
		"舊的佇列跟不上速度。",
		"這讓整體變得快多了。",
	)
	if _, err := r.p.PutGlossary(ctx, "global", "default", []string{"[ja] Prompt Caching => プロンプトキャッシュ"}); err != nil {
		t.Fatal(err)
	}
	seedSummaryArtifact(t, r, it.ID, "Overview of Prompt Caching migration.", []string{"Caching cuts latency"})

	over := map[string]any{
		"stages": map[string]any{
			"translate": map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "translate-default", "reflect": true},
		},
		"language": map[string]any{
			"targets":          []any{"zh-Hans", "ja"},
			"variant_strategy": "convert",
		},
		"agent": map[string]any{"on_validation_failure": "requeue"},
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate, Until: StageTranslate, Overrides: over}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if st := latestStage(t, r, it.ID, StageTranslate); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("translate = %+v，預期 awaiting_agent", st)
	}

	// 省略 kinds 時預設只領 segment 與 correct，不應領到 translate。
	if defGot, err := r.p.ClaimAgentTasks(ctx, "a1", nil, 10); err != nil || len(defGot) != 0 {
		t.Fatalf("省略 kinds 不應領到 translate：%+v, %v", defGot, err)
	}
	tasks, err := r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageTranslate}, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("ClaimAgentTasks(translate) = %+v, %v", tasks, err)
	}
	at := tasks[0]
	if at.Kind != StageTranslate || at.TargetLang != "ja" || at.Chunk != 1 || at.Chunks != 1 {
		t.Errorf("任務欄位 = %+v", at)
	}
	if len(at.Cues) != 2 || !strings.Contains(at.Cues[0].Text, llm.SplitMarker) {
		t.Errorf("句群 cues = %+v，預期含切分標記", at.Cues)
	}
	if !strings.Contains(at.Prompt.User, "Overview of Prompt Caching migration.") || !strings.Contains(at.Prompt.User, "プロンプトキャッシュ") {
		t.Errorf("prompt user 應含摘要與詞彙表：%s", at.Prompt.User)
	}
	if !strings.Contains(at.Prompt.System, "initial_translation") {
		t.Errorf("prompt system 應含 reflect 指示：%s", at.Prompt.System)
	}
	itemProps := at.OutputSchema["properties"].(map[string]any)["cues"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if _, ok := itemProps["reflection"]; !ok {
		t.Errorf("reflect=true 時 output_schema 應含 reflection：%v", at.OutputSchema)
	}

	// 1. 句群缺少切分標記時應回 validation_failed（ReasonAlignment），且保留租約。
	badMarker, _ := json.Marshal(map[string]any{"cues": []map[string]any{
		{"i": 1, "initial_translation": "i1", "reflection": "r1", "text": "プロンプトキャッシュへ移行した理由は古いキューが追いつかなかったからです。"},
		{"i": 3, "initial_translation": "i3", "reflection": "r3", "text": "これにより大幅に高速化されました。"},
	}})
	err = r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: badMarker})
	ae := agentErr(t, err, AgentCodeValidationFailed)
	if ae.Reason != llm.ReasonAlignment || ae.Returned {
		t.Fatalf("切分標記不符錯誤 = %+v，預期 alignment 且保留租約", ae)
	}

	// 2. 詞彙表規則未遵守應回 glossary。
	badGlossary, _ := json.Marshal(map[string]any{"cues": []map[string]any{
		{"i": 1, "initial_translation": "i1", "reflection": "r1", "text": "キャッシュへ移行した理由は" + llm.SplitMarker + "古いキューが追いつかなかったからです。"},
		{"i": 3, "initial_translation": "i3", "reflection": "r3", "text": "これにより大幅に高速化されました。"},
	}})
	err = r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: badGlossary})
	if ae := agentErr(t, err, AgentCodeValidationFailed); ae.Reason != llm.ReasonGlossary || ae.Returned {
		t.Fatalf("詞彙表失敗 = %+v", ae)
	}

	// 3. 第 3 次失敗放回佇列（AGT-R6）。
	err = r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: badMarker})
	if ae := agentErr(t, err, AgentCodeValidationFailed); !ae.Returned {
		t.Fatalf("第 3 次失敗應放回佇列：%+v", ae)
	}
	if st := latestStage(t, r, it.ID, StageTranslate); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("放回後狀態 = %s，預期 awaiting_agent", st.Status)
	}

	// 重新領取並提交正確結果（含切分標記與 reflection）。
	tasks, err = r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageTranslate}, 10)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("重新領取失敗 = %+v, %v", tasks, err)
	}
	at = tasks[0]
	good, _ := json.Marshal(map[string]any{"cues": []map[string]any{
		{
			"i": 1, "initial_translation": "初期1", "reflection": "檢查句群切分與詞彙",
			"text": "プロンプトキャッシュへ移行した理由は" + llm.SplitMarker + "古いキューが追いつかなかったからです。",
		},
		{
			"i": 3, "initial_translation": "初期3", "reflection": "語氣自然化",
			"text": "これにより大幅に高速化されました。",
		},
	}})
	if err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: good, ModelReported: "claude-sonnet"}); err != nil {
		t.Fatalf("提交合法譯文失敗：%v", err)
	}
	r.run()

	st := latestStage(t, r, it.ID, StageTranslate)
	if st.Status != store.StatusDone || st.Executor != ExecutorAgent || st.CacheKey != "" {
		t.Fatalf("translate = %+v，預期 done、executor agent、無步驟層 cache_key", st)
	}
	// OpenCC 目標應以 opencc 確定性產出，LLM 目標應保留拆回的 3 句、reflection 與 agentProvenance。
	zhTr, err := r.p.Cues(ctx, it.ID, CuesQuery{Lang: "zh-Hans", Variant: string(subtitle.VariantTranslated), ToMS: -1})
	if err != nil || len(zhTr.Cues) != 3 {
		t.Fatalf("zh-Hans OpenCC 譯文 = %+v, %v", zhTr, err)
	}
	jaTr, err := r.p.Cues(ctx, it.ID, CuesQuery{Lang: "ja", Variant: string(subtitle.VariantTranslated), ToMS: -1})
	if err != nil {
		t.Fatal(err)
	}
	wantTexts := []string{
		"プロンプトキャッシュへ移行した理由は",
		"古いキューが追いつかなかったからです。",
		"これにより大幅に高速化されました。",
	}
	if got := cueTexts(jaTr); !slices.Equal(got, wantTexts) {
		t.Errorf("ja 譯文 = %q，預期 %q", got, wantTexts)
	}
	if jaTr.Cues[0].Reflection != "檢查句群切分與詞彙" || jaTr.Cues[1].Reflection != "" || jaTr.Cues[2].Reflection != "語氣自然化" {
		t.Errorf("ja 反思保留不符預期：%+v", jaTr.Cues)
	}
	arts, err := r.st.Read().CurrentArtifacts(ctx, it.ID, "transcript")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range arts {
		if a.Variant != string(subtitle.VariantTranslated) {
			continue
		}
		var prov map[string]any
		_ = json.Unmarshal(a.Provenance, &prov)
		switch a.Lang {
		case "zh-Hans":
			if prov["executor"] != ExecutorOpenCC || prov["cache_key"] == "" {
				t.Errorf("zh-Hans 來源紀錄 = %v", prov)
			}
		case "ja":
			if prov["executor"] != ExecutorAgent || prov["agent"] != "claude-code" || prov["model_reported"] != "claude-sonnet" || prov["model_verified"] != false {
				t.Errorf("ja 來源紀錄 = %v", prov)
			}
			if _, ok := prov["provider"]; ok {
				t.Errorf("ja 來源紀錄不應含 provider：%v", prov)
			}
			if _, ok := prov["cache_key"]; ok {
				t.Errorf("ja 來源紀錄不應含 cache_key：%v", prov)
			}
		}
	}
	if len(fake.requests()) != 0 {
		t.Errorf("agent 流程不應呼叫 provider：%d", len(fake.requests()))
	}

	// 同設定改用 api 重跑：OpenCC 可命中快取，但 ja 的 agent chunk 絕不能重用。
	fake.answer = func(_ int, req trnReq) []llm.Cue {
		out := make([]llm.Cue, len(req.cues))
		for k, c := range req.cues {
			n := strings.Count(c.Text, llm.SplitMarker) + 1
			parts := make([]string, n)
			for j := range parts {
				parts[j] = fmt.Sprintf("プロンプトキャッシュの文%d。", c.I+j)
			}
			out[k] = llm.Cue{I: c.I, Text: strings.Join(parts, llm.SplitMarker)}
		}
		return out
	}
	// reflect=true 時須回傳 initial_translation 與 reflection，讓 API 重跑在第一次請求就通過驗證。
	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client {
		return &prfLLM{answer: func(_ int, req llm.Request) llm.Response {
			resp, err := fake.Complete(context.Background(), req)
			if err != nil {
				return llm.Response{}
			}
			var dec struct {
				Cues []llm.Cue `json:"cues"`
			}
			_ = json.Unmarshal(resp.Output, &dec)
			out := make([]map[string]any, len(dec.Cues))
			for k, c := range dec.Cues {
				out[k] = map[string]any{"i": c.I, "initial_translation": c.Text, "reflection": "api reflection", "text": c.Text}
			}
			b, _ := json.Marshal(map[string]any{"cues": out})
			return llm.Response{Output: b}
		}}
	}
	apiOver := map[string]any{
		"stages": map[string]any{
			"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "translate-default", "reflect": true},
		},
		"language": map[string]any{
			"targets":          []any{"zh-Hans", "ja"},
			"variant_strategy": "convert",
		},
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate, Until: StageTranslate, Overrides: apiOver}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if len(fake.requests()) != 1 {
		t.Errorf("api 重跑應重新呼叫 provider 1 次（不重用 agent chunk），實際 %d", len(fake.requests()))
	}
}

func TestProofreadAgentFlow(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	r, it := newTrnRig(t, fake, map[string]any{"max_tokens": 30, "context_cues": 1},
		"We use Prompt Caching in production.",
		"This makes serving much faster for users.",
	)
	if _, err := r.p.PutGlossary(ctx, "global", "default", []string{"[zh-Hant] Prompt Caching => 提示快取"}); err != nil {
		t.Fatal(err)
	}
	seedSummaryArtifact(t, r, it.ID, "Production caching architecture.", nil)
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們在正式環境使用提示詞快取。", "這讓服務對使用者變得更快。")

	r.p.prompts = fakeStagePrompts{kind: StageProofread, body: "校對 {{source_lang}} -> {{target_lang}}。{{glossary}}"}
	over := map[string]any{
		"stages": map[string]any{
			"proofread": map[string]any{
				"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "proofread-default",
				"reflect": true, "min_similarity": 0.25,
			},
		},
		"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageProofread, Until: StageProofread, Overrides: over}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if st := latestStage(t, r, it.ID, StageProofread); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("proofread = %+v，預期 awaiting_agent", st)
	}

	if defGot, err := r.p.ClaimAgentTasks(ctx, "a1", nil, 10); err != nil || len(defGot) != 0 {
		t.Fatalf("省略 kinds 不應領到 proofread：%+v, %v", defGot, err)
	}
	tasks, err := r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageProofread}, 10)
	if err != nil || len(tasks) < 1 {
		t.Fatalf("ClaimAgentTasks(proofread) = %+v, %v", tasks, err)
	}
	for _, at := range tasks {
		if at.Kind != StageProofread || at.TargetLang != "zh-Hant-TW" {
			t.Errorf("proofread 任務 = %+v", at)
		}
		if len(at.ProofreadCues) == 0 || len(at.Cues) != 0 || len(at.Context) != 0 {
			t.Errorf("proofread 應只填 proofread_cues：%+v", at)
		}
		rawTask, _ := json.Marshal(at)
		var taskJSON map[string]any
		_ = json.Unmarshal(rawTask, &taskJSON)
		if _, has := taskJSON["proofread_context"]; !has {
			t.Errorf("proofread chunk %d JSON 應包含 proofread_context：%s", at.Chunk, string(rawTask))
		}
		if _, has := taskJSON["cues"]; has {
			t.Errorf("proofread JSON 不應包含 cues：%s", string(rawTask))
		}
		if _, has := taskJSON["context"]; has {
			t.Errorf("proofread JSON 不應包含 context：%s", string(rawTask))
		}
		if at.Chunk > 1 && len(at.ProofreadContext) == 0 {
			t.Errorf("chunk %d 應含 proofread_context：%v", at.Chunk, at)
		}
		if !strings.Contains(at.Prompt.User, "Production caching architecture.") || !strings.Contains(at.Prompt.User, "提示快取") {
			t.Errorf("prompt user 應含摘要與詞彙表：%s", at.Prompt.User)
		}
		// 驗證低相似度或違反詞彙表被拒絕。
		bad, _ := json.Marshal(map[string]any{"cues": []map[string]any{
			{"i": at.ProofreadCues[0].I, "reflection": "bad", "text": "完全不相干的新句子內容測試。"},
		}})
		err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: bad})
		ae := agentErr(t, err, AgentCodeValidationFailed)
		if ae.Returned {
			t.Fatalf("第 1 次失敗應保留租約：%+v", ae)
		}
		// 提交合規校對結果。
		outCues := make([]map[string]any, len(at.ProofreadCues))
		for k, pc := range at.ProofreadCues {
			fixed := strings.ReplaceAll(pc.Draft, "提示詞快取", "提示快取")
			outCues[k] = map[string]any{"i": pc.I, "reflection": fmt.Sprintf("校對第%d句", pc.I), "text": fixed}
		}
		good, _ := json.Marshal(map[string]any{"cues": outCues})
		if err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: good, ModelReported: "claude-opus"}); err != nil {
			t.Fatalf("提交 proofread chunk %d 失敗：%v", at.Chunk, err)
		}
	}
	r.run()

	st := latestStage(t, r, it.ID, StageProofread)
	if st.Status != store.StatusDone || st.Executor != ExecutorAgent || st.CacheKey != "" {
		t.Fatalf("proofread = %+v，預期 done、agent、無 cache_key", st)
	}
	tr, err := r.p.Cues(ctx, it.ID, CuesQuery{Lang: "zh-Hant-TW", Variant: string(subtitle.VariantProofread), ToMS: -1})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"我們在正式環境使用提示快取。", "這讓服務對使用者變得更快。"}
	if got := cueTexts(tr); !slices.Equal(got, want) {
		t.Errorf("proofread 結果 = %q，預期 %q", got, want)
	}
	if tr.Cues[0].Reflection != "校對第1句" || tr.Cues[1].Reflection != "校對第2句" {
		t.Errorf("proofread 反思 = %+v", tr.Cues)
	}
	art, err := r.st.Read().Artifact(ctx, st.ArtifactID)
	if err != nil {
		t.Fatal(err)
	}
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != ExecutorAgent || prov["agent"] != "claude-code" || prov["model_reported"] != "claude-opus" || prov["model_verified"] != false {
		t.Errorf("proofread provenance = %v", prov)
	}
	if _, ok := prov["cache_key"]; ok {
		t.Errorf("agent proofread 不應有 cache_key：%v", prov)
	}

	// 同設定改用 api 重跑：不重用 agent chunk。
	prf := &prfLLM{}
	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return prf }
	apiOver := map[string]any{
		"stages": map[string]any{
			"proofread": map[string]any{
				"executor": "api", "provider": "anthropic", "model": "m", "prompt": "proofread-default",
				"reflect": true, "min_similarity": 0.25,
			},
		},
		"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageProofread, Until: StageProofread, Overrides: apiOver}); err != nil {
		t.Fatal(err)
	}
	r.run()
	if len(prf.reqs) != len(tasks) {
		t.Errorf("api 重跑應呼叫 provider %d 次（不重用 agent chunk），實際 %d", len(tasks), len(prf.reqs))
	}
}

// translate 與 proofread 的 AgentSweeper 逾時與 switch-executor（含部分 agent、部分 api 混合來源紀錄）。
func TestTranslateAndProofreadTimeoutAndSwitch(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	r, it := newTrnRig(t, fake, nil, "Alpha sentence.", "Beta sentence.")
	over := map[string]any{
		"stages": map[string]any{
			"translate": map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "translate-default"},
		},
		"language": map[string]any{"targets": []any{"ja"}},
		"agent":    map[string]any{"timeout": "2h", "on_timeout": "fallback_api"},
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate, Until: StageTranslate, Overrides: over}); err != nil {
		t.Fatal(err)
	}
	r.run()
	// 逾時沒人領取：自動改用 API。
	r.clk.Advance(3 * time.Hour)
	if err := r.p.AgentSweeper().Run(ctx); err != nil {
		t.Fatal(err)
	}
	r.run()
	st := latestStage(t, r, it.ID, StageTranslate)
	if st.Status != store.StatusDone || st.Executor != ExecutorAgent || len(fake.requests()) != 1 {
		t.Fatalf("translate fallback = %+v, calls=%d", st, len(fake.requests()))
	}
	art, _ := r.st.Read().Artifact(ctx, st.ArtifactID)
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != ExecutorAPI {
		t.Errorf("translate fallback 來源紀錄應為 api：%v", prov)
	}

	// proofread 兩個 chunk：第 1 個由 agent 提交，第 2 個用 SwitchStageExecutor 改用 API。
	r2, it2 := newTrnRig(t, &trnLLM{}, map[string]any{"max_tokens": 30},
		"We use Prompt Caching in production.",
		"This makes serving much faster for users.",
	)
	seedVariant(t, r2, it2, subtitle.VariantTranslated, "zh-Hant-TW", "我們在正式環境使用提示快取。", "這讓服務對使用者變得更快。")
	prf := &prfLLM{}
	r2.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return prf }
	r2.p.prompts = fakeStagePrompts{kind: StageProofread, body: "校對 {{source_lang}} -> {{target_lang}}"}
	if _, err := r2.p.Rerun(ctx, it2.ID, RerunRequest{From: StageProofread, Until: StageProofread, Overrides: map[string]any{
		"stages": map[string]any{
			"proofread": map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "proofread-default"},
		},
		"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
	}}); err != nil {
		t.Fatal(err)
	}
	r2.run()
	tasks, err := r2.p.ClaimAgentTasks(ctx, "claude-code", []string{StageProofread}, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("領取第 1 個 chunk 失敗：%+v, %v", tasks, err)
	}
	at := tasks[0]
	good, _ := json.Marshal(map[string]any{"cues": []map[string]any{
		{"i": at.ProofreadCues[0].I, "reflection": "ok", "text": at.ProofreadCues[0].Draft},
	}})
	if err := r2.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: good, ModelReported: "claude-opus"}); err != nil {
		t.Fatal(err)
	}
	sw, err := r2.p.SwitchStageExecutor(ctx, it2.ID, StageProofread, ExecutorAPI)
	if err != nil || len(sw.Tasks) != 1 {
		t.Fatalf("SwitchStageExecutor(proofread) = %+v, %v", sw, err)
	}
	r2.run()
	st2 := latestStage(t, r2, it2.ID, StageProofread)
	if st2.Status != store.StatusDone || st2.CacheKey != "" || len(prf.reqs) != 1 {
		t.Fatalf("mixed proofread = %+v, api calls=%d", st2, len(prf.reqs))
	}
	art2, _ := r2.st.Read().Artifact(ctx, st2.ArtifactID)
	var prov2 map[string]any
	_ = json.Unmarshal(art2.Provenance, &prov2)
	if prov2["executor"] != ExecutorAgent || prov2["provider"] != "anthropic" || prov2["model_reported"] != "claude-opus" || prov2["model_verified"] != false {
		t.Errorf("混合 provenance = %v", prov2)
	}
}

// 審查修正 1：切換成 API 後若發生 budget_blocked，恢復重試時須保留 builtin executor，不退回 agent/awaiting_agent。
func TestSwitchedAPIExecutorPreservedAfterBudgetBlockedRetry(t *testing.T) {
	ctx := context.Background()
	fake := &costLLM{}
	cr := newCostRig(t, fake, cost.Options{}, map[string]any{"per_item_usd": 0.0001})
	if _, err := cr.p.Rerun(ctx, cr.it.ID, RerunRequest{
		From: StageCorrect, Until: StageCorrect,
		Overrides: stagesOver(StageCorrect, map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "correct-default"}),
	}); err != nil {
		t.Fatal(err)
	}
	cr.run()
	if st := latestStage(t, cr.rig, cr.it.ID, StageCorrect); st.Status != store.StatusAwaitingAgent {
		t.Fatalf("前置條件 correct = %+v，預期 awaiting_agent", st)
	}
	sw, err := cr.p.SwitchStageExecutor(ctx, cr.it.ID, StageCorrect, ExecutorAPI)
	if err != nil || len(sw.Tasks) == 0 {
		t.Fatalf("SwitchStageExecutor = %+v, %v", sw, err)
	}
	cr.run()
	st := latestStage(t, cr.rig, cr.it.ID, StageCorrect)
	if st.Status != store.StatusBlocked || st.BlockReason != "budget_blocked" {
		t.Fatalf("切換成 API 後應停在 budget_blocked：%+v", st)
	}
	cr.setBudget(map[string]any{"per_item_usd": 10.0})
	if _, err := cr.p.RetryTask(ctx, sw.Tasks[0]); err != nil {
		t.Fatalf("RetryTask：%v", err)
	}
	cr.run()
	stDone := latestStage(t, cr.rig, cr.it.ID, StageCorrect)
	if stDone.Status != store.StatusDone || stDone.Executor != ExecutorAgent {
		t.Fatalf("恢復後 correct = %+v，預期 done 且 stage executor=agent", stDone)
	}
	art, _ := cr.st.Read().Artifact(ctx, stDone.ArtifactID)
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != ExecutorAPI {
		t.Errorf("恢復後來源紀錄應為 api：%v", prov)
	}
	if fake.callCount() != 4 {
		t.Errorf("API 呼叫次數 = %d，預期 4", fake.callCount())
	}
}

// 審查修正 2：混合 Agent + API 時，即使 API chunk 以逐句 ChunkFallback 結束，來源紀錄仍保留 provider 與 model。
func TestMixedAgentAndAPIChunkFallbackProvenance(t *testing.T) {
	ctx := context.Background()
	r, it := newTrnRig(t, &trnLLM{}, map[string]any{"max_tokens": 30},
		"We use Prompt Caching in production.",
		"This makes serving much faster for users.",
	)
	seedVariant(t, r, it, subtitle.VariantTranslated, "zh-Hant-TW", "我們在正式環境使用提示快取。", "這讓服務對使用者變得更快。")
	prf := &prfLLM{
		answer: func(_ int, req llm.Request) llm.Response {
			// 回傳空文字使 API chunk 驗證重試用盡並進入 ChunkFallback。
			return llm.Response{Output: []byte(`{"cues":[{"i":2,"reflection":"empty","text":""}]}`)}
		},
	}
	r.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return prf }
	r.p.prompts = fakeStagePrompts{kind: StageProofread, body: "校對 {{source_lang}} -> {{target_lang}}"}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageProofread, Until: StageProofread, Overrides: map[string]any{
		"stages": map[string]any{
			"proofread": map[string]any{"executor": "agent", "provider": "anthropic", "model": "m", "prompt": "proofread-default"},
		},
		"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
	}}); err != nil {
		t.Fatal(err)
	}
	r.run()
	tasks, err := r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageProofread}, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("領取第 1 個 chunk：%v", err)
	}
	at := tasks[0]
	good, _ := json.Marshal(map[string]any{"cues": []map[string]any{
		{"i": at.ProofreadCues[0].I, "reflection": "ok", "text": at.ProofreadCues[0].Draft},
	}})
	if err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: good, ModelReported: "claude-opus"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.SwitchStageExecutor(ctx, it.ID, StageProofread, ExecutorAPI); err != nil {
		t.Fatal(err)
	}
	r.run()
	st := latestStage(t, r, it.ID, StageProofread)
	if st.Status != store.StatusDone {
		t.Fatalf("proofread = %+v，預期 done", st)
	}
	art, _ := r.st.Read().Artifact(ctx, st.ArtifactID)
	var prov map[string]any
	_ = json.Unmarshal(art.Provenance, &prov)
	if prov["executor"] != ExecutorAgent || prov["provider"] != "anthropic" || prov["model"] != "m" || prov["model_verified"] != false {
		t.Errorf("API chunk fallback 混合 provenance 應保留 provider 與 model：%v", prov)
	}
}

// 審查修正 3：translate/proofread 的 chunk 已有結果時，重複 SubmitAgentTask 應回 lease_expired 而非 internal_error。
func TestDuplicateSubmitOnFinishedChunkReturnsLeaseExpired(t *testing.T) {
	ctx := context.Background()
	r, it := newTrnRig(t, &trnLLM{}, nil, "Alpha sentence.")
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate, Until: StageTranslate, Overrides: map[string]any{
		"stages":   map[string]any{"translate": map[string]any{"executor": "agent", "prompt": "translate-default"}},
		"language": map[string]any{"targets": []any{"ja"}},
	}}); err != nil {
		t.Fatal(err)
	}
	r.run()
	at := claim(t, r, "a1", 1) // incorrect kind helper; claim translate below
	_ = at
	tasks, err := r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageTranslate}, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("領取失敗：%+v, %v", tasks, err)
	}
	t0 := tasks[0]
	// 模擬併發提交已完成 chunk，但任務列尚未標記 done 的競爭狀態。
	tk := taskByID(t, r, t0.TaskID)
	if err := r.st.Tx(ctx, func(tx *store.Repo) error {
		_, err := tx.FinishLLMChunk(ctx, tk.StageRunID, *tk.ChunkIndex, store.ChunkResult{
			Status: store.ChunkDone, Output: json.RawMessage(`{"cues":[{"i":1,"text":"アルファ文。"}]}`), Usage: json.RawMessage(`{}`),
			By: store.ChunkProducer{Executor: ExecutorAgent, Agent: "claude-code"},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	subErr := r.p.SubmitAgentTask(ctx, "claude-code", t0.TaskID, t0.LeaseToken, AgentSubmission{
		Output: json.RawMessage(`{"cues":[{"i":1,"text":"アルファ文。"}]}`),
	})
	agentErr(t, subErr, AgentCodeLeaseExpired)
}

// 審查修正 4：領取後詞彙表被編輯時，SubmitAgentTask 仍依領取時凍結在 plan_json 的詞彙表驗證。
func TestTranslateAndProofreadAgentFreezeGlossary(t *testing.T) {
	ctx := context.Background()
	r, it := newTrnRig(t, &trnLLM{}, nil, "We use Prompt Caching.")
	if _, err := r.p.PutGlossary(ctx, "global", "default", []string{"[ja] Prompt Caching => プロンプトキャッシュ"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.Rerun(ctx, it.ID, RerunRequest{From: StageTranslate, Until: StageTranslate, Overrides: map[string]any{
		"stages":   map[string]any{"translate": map[string]any{"executor": "agent", "prompt": "translate-default"}},
		"language": map[string]any{"targets": []any{"ja"}},
	}}); err != nil {
		t.Fatal(err)
	}
	r.run()
	tasks, err := r.p.ClaimAgentTasks(ctx, "claude-code", []string{StageTranslate}, 1)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("領取失敗：%+v, %v", tasks, err)
	}
	at := tasks[0]
	// 領取之後修改全域詞彙表。
	if _, err := r.p.PutGlossary(ctx, "global", "default", []string{"[ja] Prompt Caching => キャッシュ機構"}); err != nil {
		t.Fatal(err)
	}
	// 依照領取時的 prompt（プロンプトキャッシュ）提交應通過。
	good := json.RawMessage(`{"cues":[{"i":1,"text":"プロンプトキャッシュを使います。"}]}`)
	if err := r.p.SubmitAgentTask(ctx, "claude-code", at.TaskID, at.LeaseToken, AgentSubmission{Output: good}); err != nil {
		t.Fatalf("凍結詞彙表後提交應通過：%v", err)
	}
}

// 審查修正 Round 2 #1：多目標下某目標先重用快取、另一目標因 budget_blocked 停下後修改詞彙表再重試，
// 應從既有 plan_json 還原凍結的 Targets 與 Glossary，不混入新詞彙表的快取鍵。
func TestBlockedTranslateRetryRestoresFrozenPlanAndKeys(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	cr := newCostRig(t, &costLLM{}, cost.Options{}, map[string]any{"per_item_usd": 10.0})
	// 讓 trnLLM 用在 costRig：覆蓋 Prompts 與 LLM client（保留 cost 記帳）。
	cr.p.prompts = trnPrompts{}
	cr.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return fake }
	seedVariant(t, cr.rig, cr.it, subtitle.VariantCorrected, "en", "We use Prompt Caching.")
	if _, err := cr.p.PutGlossary(ctx, "global", "default", []string{
		"[zh-Hant] Prompt Caching => 提示快取",
		"[ja] Prompt Caching => プロンプトキャッシュ",
	}); err != nil {
		t.Fatal(err)
	}
	fake.answer = func(_ int, req trnReq) []llm.Cue {
		if req.target == "ja" {
			return []llm.Cue{{I: 1, Text: "プロンプトキャッシュを使います。"}}
		}
		return []llm.Cue{{I: 1, Text: "我們使用提示快取。"}}
	}
	// 先只跑 zh-Hant-TW，使該目標已有現行譯文快取。
	if _, err := cr.p.Rerun(ctx, cr.it.ID, RerunRequest{
		From: StageTranslate, Until: StageTranslate,
		Overrides: map[string]any{
			"stages":   map[string]any{"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "translate-default"}},
			"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cr.run()

	// 改用多目標 [zh-Hant-TW, ja] 且設定低預算：zh-Hant-TW 命中快取（未建 chunk），ja 建 chunk 1 並觸發 budget_blocked。
	cr.setBudget(map[string]any{"per_item_usd": 0.0001})
	if _, err := cr.p.Rerun(ctx, cr.it.ID, RerunRequest{
		From: StageTranslate, Until: StageTranslate,
		Overrides: map[string]any{
			"stages":   map[string]any{"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "translate-default"}},
			"language": map[string]any{"targets": []any{"zh-Hant-TW", "ja"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cr.run()
	st := latestStage(t, cr.rig, cr.it.ID, StageTranslate)
	if st.Status != store.StatusBlocked || st.BlockReason != "budget_blocked" {
		t.Fatalf("預期 budget_blocked：%+v", st)
	}
	blockedTask, err := cr.st.Read().TaskByStageRun(ctx, st.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 停住期間修改全域詞彙表（兩個目標都改）。
	if _, err := cr.p.PutGlossary(ctx, "global", "default", []string{
		"[zh-Hant] Prompt Caching => 快取提示詞",
		"[ja] Prompt Caching => キャッシュ機構",
	}); err != nil {
		t.Fatal(err)
	}
	// 調高預算並重試：應沿用凍結計畫，只送出 ja（使用舊詞彙表「プロンプトキャッシュ」），不新增 zh-Hant-TW 的 chunk。
	cr.setBudget(map[string]any{"per_item_usd": 10.0})
	beforeReqs := len(fake.requests())
	if _, err := cr.p.RetryTask(ctx, blockedTask.ID); err != nil {
		t.Fatalf("RetryTask：%v", err)
	}
	cr.run()
	if st := latestStage(t, cr.rig, cr.it.ID, StageTranslate); st.Status != store.StatusDone {
		t.Fatalf("重試後 translate = %+v，預期 done", st)
	}
	afterReqs := fake.requests()[beforeReqs:]
	if len(afterReqs) != 1 || afterReqs[0].target != "ja" || !strings.Contains(afterReqs[0].prefix, "プロンプトキャッシュ") {
		t.Fatalf("重試請求應沿用凍結計畫與詞彙表：%+v", afterReqs)
	}
	chunks, err := cr.st.Read().LLMChunks(ctx, st.ID)
	if err != nil || len(chunks) != 1 {
		t.Fatalf("不應為 zh-Hant-TW 建立新 chunk：%+v, %v", chunks, err)
	}
}

// 審查修正 Round 3 #2：多目標下先重用快取的目標在 budget_blocked 期間若檔案遺失，重試時應以凍結詞彙表補回 chunk 並組裝全部目標。
func TestBlockedTranslateRetryBackfillsMissingReusedTarget(t *testing.T) {
	ctx := context.Background()
	fake := &trnLLM{}
	cr := newCostRig(t, &costLLM{}, cost.Options{}, map[string]any{"per_item_usd": 10.0})
	cr.p.prompts = trnPrompts{}
	cr.p.llm.NewClient = func(llm.ProviderConfig, string) llm.Client { return fake }
	seedVariant(t, cr.rig, cr.it, subtitle.VariantCorrected, "en", "We use Prompt Caching.")
	if _, err := cr.p.PutGlossary(ctx, "global", "default", []string{
		"[zh-Hant] Prompt Caching => 提示快取",
		"[ja] Prompt Caching => プロンプトキャッシュ",
	}); err != nil {
		t.Fatal(err)
	}
	fake.answer = func(_ int, req trnReq) []llm.Cue {
		if req.target == "ja" {
			return []llm.Cue{{I: 1, Text: "プロンプトキャッシュを使います。"}}
		}
		return []llm.Cue{{I: 1, Text: "我們使用提示快取。"}}
	}
	if _, err := cr.p.Rerun(ctx, cr.it.ID, RerunRequest{
		From: StageTranslate, Until: StageTranslate,
		Overrides: map[string]any{
			"stages":   map[string]any{"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "translate-default"}},
			"language": map[string]any{"targets": []any{"zh-Hant-TW"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cr.run()

	cr.setBudget(map[string]any{"per_item_usd": 0.0001})
	if _, err := cr.p.Rerun(ctx, cr.it.ID, RerunRequest{
		From: StageTranslate, Until: StageTranslate,
		Overrides: map[string]any{
			"stages":   map[string]any{"translate": map[string]any{"executor": "api", "provider": "anthropic", "model": "m", "prompt": "translate-default"}},
			"language": map[string]any{"targets": []any{"zh-Hant-TW", "ja"}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	cr.run()
	st := latestStage(t, cr.rig, cr.it.ID, StageTranslate)
	if st.Status != store.StatusBlocked || st.BlockReason != "budget_blocked" {
		t.Fatalf("預期 budget_blocked：%+v", st)
	}
	blockedTask, err := cr.st.Read().TaskByStageRun(ctx, st.ID)
	if err != nil {
		t.Fatal(err)
	}

	// 移除先前記錄的 zh-Hant-TW 產物檔案，並修改全域詞彙表。
	arts, err := cr.st.Read().CurrentArtifacts(ctx, cr.it.ID, "transcript")
	if err != nil {
		t.Fatal(err)
	}
	var removed bool
	for _, a := range arts {
		if a.Lang == "zh-Hant-TW" && a.Variant == string(subtitle.VariantTranslated) {
			if err := os.Remove(filepath.Join(cr.dir, filepath.FromSlash(a.Path))); err != nil {
				t.Fatal(err)
			}
			removed = true
		}
	}
	if !removed {
		t.Fatal("找不到待移除的 zh-Hant-TW 現行譯文產物")
	}
	if _, err := cr.p.PutGlossary(ctx, "global", "default", []string{
		"[zh-Hant] Prompt Caching => 快取提示詞",
		"[ja] Prompt Caching => キャッシュ機構",
	}); err != nil {
		t.Fatal(err)
	}

	cr.setBudget(map[string]any{"per_item_usd": 10.0})
	beforeReqs := len(fake.requests())
	if _, err := cr.p.RetryTask(ctx, blockedTask.ID); err != nil {
		t.Fatalf("RetryTask：%v", err)
	}
	cr.run()
	stDone := latestStage(t, cr.rig, cr.it.ID, StageTranslate)
	if stDone.Status != store.StatusDone {
		t.Fatalf("重試後 translate = %+v，預期 done", stDone)
	}
	afterReqs := fake.requests()[beforeReqs:]
	if len(afterReqs) != 1 || afterReqs[0].target != "ja" || !strings.Contains(afterReqs[0].prefix, "プロンプトキャッシュ") {
		t.Fatalf("重試請求應沿用凍結詞彙表只補跑 ja（zh-Hant-TW 命中凍結快取鍵）：%+v", afterReqs)
	}
	chunks, err := cr.st.Read().LLMChunks(ctx, stDone.ID)
	if err != nil || len(chunks) != 2 || !chunks[0].Reused {
		t.Fatalf("補回後應有 2 個 chunk（第 1 個以凍結鍵重用、第 2 個為 ja）：%+v, %v", chunks, err)
	}
	restoredArts, err := cr.st.Read().CurrentArtifacts(ctx, cr.it.ID, "transcript")
	if err != nil {
		t.Fatal(err)
	}
	var gotZH, gotJA bool
	for _, a := range restoredArts {
		if a.Variant != string(subtitle.VariantTranslated) {
			continue
		}
		if a.Lang == "zh-Hant-TW" {
			data, err := os.ReadFile(filepath.Join(cr.dir, filepath.FromSlash(a.Path)))
			if err != nil {
				t.Fatalf("補回後的 zh-Hant-TW 檔案應存在：%v", err)
			}
			if !strings.Contains(string(data), "我們使用提示快取。") {
				t.Errorf("補回後的 zh-Hant-TW 內容應保留凍結譯文：%s", string(data))
			}
			gotZH = true
		}
		if a.Lang == "ja" {
			gotJA = true
		}
	}
	if !gotZH || !gotJA {
		t.Fatalf("重試後應具備兩個目標的現行譯文：gotZH=%v gotJA=%v", gotZH, gotJA)
	}
}

func TestSanitizeAgentText(t *testing.T) {
	cases := []struct {
		in    string
		limit int
		want  string
	}{
		{"  claude-opus \n", 100, "claude-opus"},
		{"a\x1b[31mb\u202ec\u2028d", 100, "a[31mbcd"},
		{"零一二三四五", 3, "零一二"},
	}
	for _, c := range cases {
		if got := sanitizeAgentText(c.in, c.limit); got != c.want {
			t.Errorf("sanitize(%q, %d) = %q，預期 %q", c.in, c.limit, got, c.want)
		}
	}
}

// Agent 設定的預設值與檢查。
func TestEffectiveAgent(t *testing.T) {
	as, err := Effective{}.Agent()
	if err != nil || as.MaxClaims != DefaultAgentMaxClaims || as.Lease != DefaultAgentLease || as.Timeout != DefaultAgentTimeout ||
		as.OnTimeout != OnTimeoutFallbackAPI || as.OnValidationFailure != OnValidationRequeue {
		t.Errorf("預設 = %+v, %v", as, err)
	}
	as, err = Effective{"agent": map[string]any{"max_claims": float64(2), "lease": "5m", "timeout": "1d", "on_timeout": "notify", "on_validation_failure": "fallback_api"}}.Agent()
	if err != nil || as.MaxClaims != 2 || as.Lease != 5*time.Minute || as.Timeout != 24*time.Hour || as.OnTimeout != OnTimeoutNotify || as.OnValidationFailure != OnValidationFallbackAPI {
		t.Errorf("設定 = %+v, %v", as, err)
	}
	if _, err := (Effective{"agent": map[string]any{"lease": "soon"}}).Agent(); err == nil {
		t.Error("lease 不是時間長度應失敗")
	}
	if humanDuration(24*time.Hour) != "24 小時" || humanDuration(90*time.Minute) != "90 分鐘" {
		t.Errorf("humanDuration = %q、%q", humanDuration(24*time.Hour), humanDuration(90*time.Minute))
	}
}
