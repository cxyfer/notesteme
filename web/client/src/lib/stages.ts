// 共用的管線步驟、平台、步驟狀態、錯誤類別與時間來源常數，對應後端領域列舉。

/** 平台（internal/source 的 Platform*） */
export const PLATFORMS = ["youtube", "bilibili", "podcast", "local", "subtitle"] as const;
export type Platform = (typeof PLATFORMS)[number];

/** pipeline 的步驟，依執行順序（internal/pipeline/stages.go） */
export const STAGES = [
  "metadata",
  "transcript",
  "normalize",
  "summary",
  "segment",
  "correct",
  "translate",
  "proofread",
  "sponsorblock",
  "chapters",
  "frames",
  "note",
  "publish",
] as const;
export type Stage = (typeof STAGES)[number];

/** 步驟狀態（internal/store/models.go 的 Status*） */
export const STAGE_STATUSES = [
  "pending",
  "running",
  "waiting",
  "awaiting_agent",
  "blocked",
  "done",
  "skipped",
  "failed",
] as const;
export type StageStatus = (typeof STAGE_STATUSES)[number];

/** 錯誤類別（internal/errclass） */
export const ERROR_CLASSES = [
  "retryable",
  "wait",
  "needs_action",
  "budget_blocked",
  "permanent",
] as const;
export type ErrorClass = (typeof ERROR_CLASSES)[number];

/** cue 的時間來源（GET /api/items 的 timing） */
export const TIMINGS = ["source", "merged", "silence", "interpolated", "model"] as const;
export type Timing = (typeof TIMINGS)[number];

export const READ_STATES = ["unread", "read"] as const;
export type ReadState = (typeof READ_STATES)[number];
