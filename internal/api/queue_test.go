package api

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/cxyfer/notesteme/internal/queue"
	"github.com/cxyfer/notesteme/internal/store"
)

func queueOf(t *testing.T, r *itemsRig) QueueStatus {
	t.Helper()
	rec := r.owner("GET", "/api/queue", "")
	if rec.Code != 200 {
		t.Fatalf("GET /api/queue = %d %s", rec.Code, rec.Body)
	}
	return decode[QueueStatus](t, rec)
}

func classOf(t *testing.T, q QueueStatus, class string) QueueClass {
	t.Helper()
	for _, c := range q.Lanes {
		if c.Class == class {
			return c
		}
	}
	t.Fatalf("佇列狀態沒有資源類別 %s：%+v", class, q.Lanes)
	return QueueClass{}
}

func TestQueueLimitsPatchOnlyChangesGivenClasses(t *testing.T) {
	r := newItemsRig(t)
	q := queueOf(t, r)
	if c := classOf(t, q, "download"); c.Limit != 2 || c.Paused || q.Paused {
		t.Fatalf("預設狀態：%+v", q)
	}

	rec := r.owner("PATCH", "/api/queue/limits", `{"download": 5}`)
	if rec.Code != 200 {
		t.Fatalf("PATCH = %d %s", rec.Code, rec.Body)
	}
	q = queueOf(t, r)
	if classOf(t, q, "download").Limit != 5 || classOf(t, q, "asr").Limit != 3 || classOf(t, q, "llm").Limit != 4 {
		t.Errorf("只應改 download：%+v", q.Lanes)
	}
}

func TestQueueLimitsRejectBadInput(t *testing.T) {
	r := newItemsRig(t)
	for name, body := range map[string]string{
		"不認識的類別":    `{"gpu": 2}`,
		"local 不開放": `{"local": 2}`,
		"零":         `{"download": 0}`,
		"負數":        `{"download": -3}`,
		"不是整數":      `{"download": "many"}`,
		"超過最大值":     `{"download": 65}`,
		"極大的值":      `{"download": 1000000000}`,
	} {
		rec := r.owner("PATCH", "/api/queue/limits", body)
		if rec.Code != 422 {
			t.Errorf("%s：status = %d %s", name, rec.Code, rec.Body)
		}
	}
	if c := classOf(t, queueOf(t, r), "download"); c.Limit != 2 {
		t.Errorf("被拒絕的請求不應改動設定：%+v", c)
	}
}

func TestQueuePauseAndResume(t *testing.T) {
	r := newItemsRig(t)

	// 沒有 body：整個佇列。
	if rec := r.owner("POST", "/api/queue/pause", ""); rec.Code != 200 {
		t.Fatalf("pause = %d %s", rec.Code, rec.Body)
	}
	if q := queueOf(t, r); !q.Paused {
		t.Fatalf("整個佇列應暫停：%+v", q)
	}
	if rec := r.owner("POST", "/api/queue/resume", ""); rec.Code != 200 {
		t.Fatalf("resume = %d %s", rec.Code, rec.Body)
	}
	if q := queueOf(t, r); q.Paused {
		t.Fatalf("整個佇列應恢復：%+v", q)
	}

	// 指定類別：只作用在該類別。
	if rec := r.owner("POST", "/api/queue/pause", `{"class":"asr"}`); rec.Code != 200 {
		t.Fatalf("pause asr = %d %s", rec.Code, rec.Body)
	}
	q := queueOf(t, r)
	if q.Paused || !classOf(t, q, "asr").Paused || classOf(t, q, "download").Paused {
		t.Fatalf("只應暫停 asr：%+v", q)
	}
	if rec := r.owner("POST", "/api/queue/resume", `{"class":"asr"}`); rec.Code != 200 {
		t.Fatalf("resume asr = %d %s", rec.Code, rec.Body)
	}
	if q := queueOf(t, r); classOf(t, q, "asr").Paused {
		t.Fatalf("asr 應恢復：%+v", q)
	}

	// 不認識的類別：422。
	for _, path := range []string{"/api/queue/pause", "/api/queue/resume"} {
		if rec := r.owner("POST", path, `{"class":"gpu"}`); rec.Code != 422 {
			t.Errorf("%s 不認識的類別 = %d %s", path, rec.Code, rec.Body)
		}
	}
}

// 狀態頁列出任務與影音代號；pending 的第一筆就是下一個會被領取的任務。
func TestQueueListsTasksWithItemsAndCounts(t *testing.T) {
	r := newItemsRig(t)
	for _, id := range []string{"abc123xxxxx", "def456xxxxx"} {
		if rec := r.owner("POST", "/api/items", `{"url":"https://www.youtube.com/watch?v=`+id+`"}`); rec.Code != 201 {
			t.Fatalf("新增 %s：%d %s", id, rec.Code, rec.Body)
		}
	}
	q := queueOf(t, r)
	if len(q.Tasks) != 2 || q.Tasks[0].Item != "yt:abc123xxxxx" || q.Tasks[0].State != "pending" ||
		q.Tasks[0].Stage != "metadata" || q.Tasks[0].ResourceClass != "download" || q.Tasks[0].ItemID == "" {
		t.Fatalf("tasks = %+v", q.Tasks)
	}
	if c := classOf(t, q, "download"); c.Waiting != 2 || c.Running != 0 {
		t.Errorf("download = %+v", c)
	}

	n, err := r.worker.RunRound(context.Background())
	if err != nil || n != 2 {
		t.Fatalf("RunRound = %d, %v", n, err)
	}
	if err := r.worker.Wait(); err != nil {
		t.Fatal(err)
	}
	// 下游任務（transcript 等）建立之後也在清單中。
	for _, task := range queueOf(t, r).Tasks {
		if task.State != "pending" || task.Stage == "metadata" {
			t.Errorf("metadata 做完之後只剩下游的 pending 任務：%+v", task)
		}
	}
}

// 有已被領取的任務時：running 只算執行中的，waiting 只算 pending（LIB-R8）。
func TestQueueWaitingExcludesRunningTasks(t *testing.T) {
	var q *queue.Queue
	r := newItemsRigAPI(t, func(d *Deps) { q = d.Queue })
	for _, id := range []string{"abc123xxxxx", "def456xxxxx", "ghi789xxxxx"} {
		if rec := r.owner("POST", "/api/items", `{"url":"https://www.youtube.com/watch?v=`+id+`"}`); rec.Code != 201 {
			t.Fatalf("新增 %s：%d %s", id, rec.Code, rec.Body)
		}
	}
	if c := classOf(t, queueOf(t, r), "download"); c.Running != 0 || c.Waiting != 3 {
		t.Fatalf("前置條件：領取前 download = %+v", c)
	}
	claimed, err := q.Claim(context.Background(), 2)
	if err != nil || len(claimed) != 2 {
		t.Fatalf("Claim = %d, %v", len(claimed), err)
	}
	st := queueOf(t, r)
	if c := classOf(t, st, "download"); c.Running != 2 || c.Waiting != 1 {
		t.Errorf("2 個執行中、1 個等待：download = %+v", c)
	}
	var leased, pending int
	for _, task := range st.Tasks {
		switch task.State {
		case "leased":
			leased++
		case "pending":
			pending++
		}
	}
	if leased != 2 || pending != 1 {
		t.Errorf("tasks：leased=%d pending=%d", leased, pending)
	}
}

func TestItemDetailShowsAttempts(t *testing.T) {
	r := newItemsRig(t)
	rec := r.owner("POST", "/api/items", `{"url":"https://www.youtube.com/watch?v=abc123xxxxx"}`)
	id := decode[itemsBody](t, rec).Items[0].ID
	detail := decode[ItemDetail](t, r.owner("GET", "/api/items/"+id, ""))
	if detail.Stages[0].Attempts != 0 {
		t.Errorf("還沒領取：attempts = %d", detail.Stages[0].Attempts)
	}
	if err := r.worker.RunUntilIdle(context.Background()); err != nil {
		t.Fatal(err)
	}
	detail = decode[ItemDetail](t, r.owner("GET", "/api/items/"+id, ""))
	if detail.Stages[0].Attempts != 1 {
		t.Errorf("做完一次：attempts = %d，預期 1", detail.Stages[0].Attempts)
	}
}

// Agent 的任務也列在 tasks（在內建 worker 的任務之後），被領取時附 Agent 與租約到期時間；
// lanes 只算內建 worker 的任務（Agent 另有自己的額度，AGT-R2），內建 worker 的持有者（worker ID）不外露。
func TestQueueListsAgentTasksWithTheirLease(t *testing.T) {
	var q *queue.Queue
	r := newItemsRigAPI(t, func(d *Deps) { q = d.Queue })
	ctx := context.Background()
	for _, id := range []string{"abc123xxxxx", "def456xxxxx"} {
		if rec := r.owner("POST", "/api/items", `{"url":"https://www.youtube.com/watch?v=`+id+`"}`); rec.Code != 201 {
			t.Fatalf("新增 %s：%d %s", id, rec.Code, rec.Body)
		}
	}
	builtin := queueOf(t, r).Tasks
	if len(builtin) != 2 {
		t.Fatalf("前置條件：tasks = %+v", builtin)
	}
	// 在第一部影音的 metadata 步驟上放兩個 Agent 任務（llm），其中一個被 Agent 領取。
	var lease time.Time
	if err := r.st.Tx(ctx, func(tx *store.Repo) error {
		runs, err := tx.StageRunsByItem(ctx, builtin[0].ItemID)
		if err != nil || len(runs) == 0 {
			return fmt.Errorf("stage runs：%v", err)
		}
		for i := 0; i < 2; i++ {
			if _, err := tx.InsertTask(ctx, store.NewTask{StageRunID: runs[0].ID, Kind: "correct", Executor: queue.ExecutorAgent,
				ResourceClass: queue.ResourceLLM}); err != nil {
				return err
			}
		}
		got, err := tx.ClaimTasks(ctx, store.ClaimOptions{Owner: "claude-code", Max: 1, Lease: 10 * time.Minute,
			Executor: queue.ExecutorAgent, AgingInterval: queue.AgingInterval})
		if err != nil || len(got) != 1 {
			return fmt.Errorf("Agent 領取 = %d, %v", len(got), err)
		}
		lease = r.clk.Now().Add(10 * time.Minute).UTC().Truncate(time.Millisecond)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Claim(ctx, 1); err != nil {
		t.Fatal(err)
	}
	st := queueOf(t, r)
	if len(st.Tasks) != 4 {
		t.Fatalf("tasks = %+v", st.Tasks)
	}
	b0, b1, a0, a1 := st.Tasks[0], st.Tasks[1], st.Tasks[2], st.Tasks[3]
	if b0.Executor != queue.ExecutorBuiltin || b0.State != "leased" || b0.Agent != "" || b0.LeaseUntil != nil ||
		b1.Executor != queue.ExecutorBuiltin || b1.State != "pending" {
		t.Errorf("內建 worker 的任務 = %+v、%+v", b0, b1)
	}
	if a0.Executor != queue.ExecutorAgent || a0.State != "leased" || a0.Agent != "claude-code" || a0.LeaseUntil == nil ||
		!a0.LeaseUntil.Equal(lease) || queue.ResourceClass(a0.ResourceClass) != queue.ResourceLLM {
		t.Errorf("被領取的 Agent 任務 = %+v（預期租約到 %v）", a0, lease)
	}
	if a1.Executor != queue.ExecutorAgent || a1.State != "pending" || a1.Agent != "" || a1.LeaseUntil != nil {
		t.Errorf("等待中的 Agent 任務 = %+v", a1)
	}
	if c := classOf(t, st, string(queue.ResourceLLM)); c.Running != 0 || c.Waiting != 0 {
		t.Errorf("llm 不計 Agent 的任務：%+v", c)
	}
	if c := classOf(t, st, string(queue.ResourceDownload)); c.Running != 1 || c.Waiting != 1 {
		t.Errorf("download = %+v", c)
	}
}
