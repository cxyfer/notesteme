package store

import (
	"encoding/json"
	"time"
)

// StageStatus 是步驟狀態（plan 第 5.3 節）。
type StageStatus string

const (
	StatusPending       StageStatus = "pending"
	StatusRunning       StageStatus = "running"
	StatusWaiting       StageStatus = "waiting"
	StatusAwaitingAgent StageStatus = "awaiting_agent"
	StatusBlocked       StageStatus = "blocked"
	StatusDone          StageStatus = "done"
	StatusSkipped       StageStatus = "skipped"
	StatusFailed        StageStatus = "failed"
)

// TaskStatus 是任務狀態（ADR-0004）。
type TaskStatus string

// TaskPriority 是任務優先序（PIPE-R9，數字越大越優先）。
type TaskPriority int

// ResourceClass 是佇列任務的資源類別（ADR-0004）。
type ResourceClass string

const (
	TaskPending TaskStatus = "pending"
	TaskLeased  TaskStatus = "leased"
	TaskDone    TaskStatus = "done"
	TaskFailed  TaskStatus = "failed"
)

// Item 是一部影音。
type Item struct {
	ID         string
	Platform   string
	ExternalID string
	Part       int
	ChannelID  string
	ProfileID  string
	// ProfileVersion 是最近一次新增或重跑用的處理方案版本；M1 的影音是 0（沒有記錄）。
	ProfileVersion int
	Overrides      json.RawMessage
	UntilStage     string
	Title          string
	URL            string
	PublishedAt    *time.Time
	DurationS      *int
	// OriginalLang 為空代表還不知道；LangSource 是 metadata | asr | detected。
	OriginalLang string
	LangSource   string
	LangMixed    bool
	Availability string
	MediaKind    string
	Metadata     json.RawMessage
	CreatedAt    time.Time
	DeletedAt    *time.Time
	// SourcePath 只有本機影音有值：inbox 與 media_roots 的檔案是絕對路徑，上傳檔是相對資料目錄的 uploads/<id>/<name>。
	SourcePath string
	// ContentSHA256 是本機檔案內容的 sha256（小寫十六進位）；還沒雜湊時為空。
	ContentSHA256 string
	// Origin 是新增的來源：OriginManual、OriginUpload 或 OriginInbox。
	Origin ItemOrigin
	// SubscriptionID 是建立這部影音的訂閱（SUB-R13）；手動新增或訂閱已刪除時是空字串。
	SubscriptionID string
	// ReadState 是 ReadUnread（新增時的預設）或 ReadRead（LIB-R19）。
	ReadState ReadState
}

// ReadState 是影音的已讀狀態（items.read_state，LIB-R19）。
type ReadState string

const (
	ReadUnread ReadState = "unread"
	ReadRead   ReadState = "read"
)

// ItemOrigin 是影音新增的來源（items.origin）。
type ItemOrigin string

const (
	OriginManual ItemOrigin = "manual"
	OriginUpload ItemOrigin = "upload"
	OriginInbox  ItemOrigin = "inbox"
)

// NewItem 是新增影音所需的欄位。
type NewItem struct {
	// ID 空白時由 store 產生；上傳檔要先知道 ID 才能決定 uploads/<id>/ 的路徑，所以由呼叫端提供。
	ID         string
	Platform   string
	ExternalID string
	Part       int
	URL        string
	ProfileID  string
	// ProfileVersion 是 ProfileID 的版本；0 代表沒有記錄。
	ProfileVersion int
	Overrides      json.RawMessage // 空代表 {}
	UntilStage     string
	// SourcePath、ContentSHA256 只用於本機影音；Origin 空白時視為 OriginManual。
	SourcePath    string
	ContentSHA256 string
	Origin        ItemOrigin
}

// ItemMeta 是 metadata 步驟取得的欄位。空字串與 nil 代表平台沒有提供，不覆蓋原有的值。
type ItemMeta struct {
	Title        string
	DurationS    *int
	PublishedAt  *time.Time
	OriginalLang string
	LangSource   string
	Availability string
	ChannelID    string
	Metadata     json.RawMessage
	// ContentSHA256 與 MediaKind 同樣：空字串代表沒有提供，不覆蓋原有的值。
	ContentSHA256 string
	MediaKind     string
}

// Channel 是頻道。
type Channel struct {
	ID         string
	Platform   string
	ExternalID string
	Title      string
	URL        string
	// Overrides 是頻道層的覆寫（PRF-R8）；沒有時是 {}。
	Overrides json.RawMessage
	UpdatedAt time.Time
}

// StageRun 是影音某個步驟的一次執行。
type StageRun struct {
	ID          string
	ItemID      string
	Stage       string
	Lang        string
	Variant     string
	Status      StageStatus
	BlockReason string
	ResumeOn    string // blocked 時機器可讀的恢復條件，例如 cookie:bilibili；其他狀態為空
	ErrorClass  string
	Message     string
	Actions     []string
	// LogExcerpt 是讓步驟 failed 或 blocked 的那次執行最後幾行 log（已遮蔽 secret，以換行分隔；PIPE-R16）；其他情況是空字串。
	LogExcerpt       string
	Executor         string
	CacheKey         string
	ImplVersion      int
	ConfigSnapshotID string
	ArtifactID       string
	NotBefore        *time.Time
	StartedAt        *time.Time
	FinishedAt       *time.Time
	CreatedAt        time.Time
}

// ExecutedRun 是一次實際執行過的步驟，附上當時生效的設定（PIPE-R13）。
type ExecutedRun struct {
	ID          string
	Stage       string
	Status      StageStatus
	StartedAt   time.Time
	FinishedAt  *time.Time
	CacheKey    string
	ImplVersion int
	// ConfigJSON 是該次 config snapshot 的生效設定。
	ConfigJSON string
}

// NewStageRun 是新增步驟所需的欄位。
type NewStageRun struct {
	ItemID           string
	Stage            string
	Lang             string
	Variant          string
	Status           StageStatus
	ConfigSnapshotID string
}

// StageState 是步驟狀態與相關說明；每個欄位都會寫入（沒有設定的視為清除）。
type StageState struct {
	Status      StageStatus
	BlockReason string
	ResumeOn    string // 只在 blocked 時寫入（格式見 errclass.Error.ResumeOn），其他狀態一律清空
	ErrorClass  string
	Message     string
	Actions     []string
	NotBefore   *time.Time
	// LogExcerpt 只有 failed 與 blocked 會帶（PIPE-R16）；空字串寫成 NULL。
	LogExcerpt string
}

// StageResult 是步驟完成後記錄的產出與快取鍵。
type StageResult struct {
	Executor    string
	CacheKey    string
	ImplVersion int
	ArtifactID  string
}

// Task 是佇列中的執行單位（ADR-0004）。
type Task struct {
	ID            string
	StageRunID    string
	Kind          string
	Executor      string
	ResourceClass ResourceClass
	State         TaskStatus
	Priority      TaskPriority
	Payload       json.RawMessage
	ChunkIndex    *int
	LeaseToken    string
	LeaseOwner    string
	LeaseUntil    *time.Time
	Attempts      int
	MaxAttempts   int
	NotBefore     *time.Time
	DeadlineAt    *time.Time
	CreatedAt     time.Time
	// AgentFailures 是目前這份租約下連續驗證失敗的提交次數（AGT-R6）；領取時歸零。
	AgentFailures int
	// ReleaseReason 是上一個持有者放回任務時給的原因（AGT-R8）。
	ReleaseReason string
	// BatchID 是任務等待的（或曾經等待、後來被移除的）batch（BATCH）；沒有時是空字串。
	BatchID string
}

// NewTask 是新增任務所需的欄位。
type NewTask struct {
	StageRunID    string
	Kind          string
	Executor      string
	ResourceClass ResourceClass
	Priority      TaskPriority
	Payload       json.RawMessage // 空代表 {}
	// ChunkIndex 是 LLM 步驟的 chunk 編號（從 1 起算）；nil 代表不是 chunk 任務（ADR-0004）。
	ChunkIndex  *int
	MaxAttempts int // 0 代表 3
	NotBefore   *time.Time
	DeadlineAt  *time.Time
}

// ClaimOptions 是領取任務的條件。
type ClaimOptions struct {
	Owner string
	// Max 是一次最多領取的任務數。
	Max int
	// Lease 是租約長度。
	Lease time.Duration
	// Executor 限定執行者（builtin、api、agent）。
	Executor string
	// ResourceClasses 限定資源類別；空代表全部。
	ResourceClasses []ResourceClass
	// Kinds 限定任務種類（步驟名稱，AGT 的 claim_tasks）；空代表全部。
	Kinds []string
	// AgingInterval 是等待多久優先度提高一級（PIPE-R9）。
	AgingInterval time.Duration
}

// Artifact 是步驟的產出。
type Artifact struct {
	ID           string
	ItemID       string
	Kind         string
	Variant      string
	Lang         string
	Format       string
	Path         string
	SHA256       string
	Size         int64
	Parents      []string
	Provenance   json.RawMessage
	SupersededBy string
	Pinned       bool
	CreatedAt    time.Time
	// CorruptAt 是發現產出檔與 sha256 不符（或不見）的時間；nil 代表沒有發現問題（NFR-REL-2）。
	CorruptAt *time.Time
}

// Probe 是一次 Probe 中某個來源的結果（SRC-R17）。
type Probe struct {
	ID        string
	ItemID    string
	RunID     string
	SourceID  string
	Lang      string
	Kind      string
	Available bool
	EstCost   *float64
	// State 是 used | rejected | unavailable；Reason 是沒有採用的原因。
	State    string
	Reason   string
	ProbedAt time.Time
}
