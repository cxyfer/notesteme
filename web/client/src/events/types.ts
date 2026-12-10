// GET /api/events 的事件（internal/events/bus.go）。SSE 用具名事件：`event: <type>`，data 是這個 JSON。
export const EVENT_TYPES = [
  "stage.status",
  "item.created",
  "item.deleted",
  "item.restored",
  "item.purged",
  // UI-4：訂閱檢查的結果（SUB-R12）
  "subscription.checked",
  "subscription.check_failed",
] as const;
export type EventType = (typeof EVENT_TYPES)[number];

export interface ServerEvent {
  type: EventType;
  /** 影音的短代號（例如 yt:abc123xxxxx） */
  item: string;
  /** 影音的內部 ID */
  item_id: string;
  stage?: string;
  status?: string;
  title?: string;
  /** 訂閱 id（subscription.*） */
  subscription?: string;
}

function isEventType(v: unknown): v is EventType {
  return typeof v === "string" && EVENT_TYPES.some((t) => t === v);
}

function optString(obj: Record<string, unknown>, key: string): string | undefined {
  const v = obj[key];
  return typeof v === "string" ? v : undefined;
}

export function parseEvent(data: string): ServerEvent | undefined {
  try {
    const raw: unknown = JSON.parse(data);
    if (typeof raw !== "object" || raw === null) return undefined;
    const obj = Object.fromEntries(Object.entries(raw));
    if (!isEventType(obj.type)) return undefined;
    const ev: ServerEvent = {
      type: obj.type,
      item: optString(obj, "item") ?? "",
      item_id: optString(obj, "item_id") ?? "",
    };
    const stage = optString(obj, "stage");
    if (stage !== undefined) ev.stage = stage;
    const status = optString(obj, "status");
    if (status !== undefined) ev.status = status;
    const title = optString(obj, "title");
    if (title !== undefined) ev.title = title;
    const subscription = optString(obj, "subscription");
    if (subscription !== undefined) ev.subscription = subscription;
    return ev;
  } catch {
    return undefined;
  }
}
