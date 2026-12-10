// 處理方案對 prompt 的引用解析與反向查詢（處理方案編輯頁與 Prompt 列表頁共用）。
import type { components } from "../api/schema";

type Profile = components["schemas"]["Profile"];

function isRecord(v: unknown): v is Record<string, unknown> {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

/** prompt 引用 <id>、<id>@default、<id>@N（D11）→ id 與版本（undefined＝跟隨預設）。 */
export function parsePromptRef(ref: string): { id: string; version?: number } {
  const [id, ver] = ref.split("@") as [string, string | undefined];
  if (!ver || ver === "default") return { id };
  const n = Number(ver);
  return Number.isInteger(n) && n >= 1 ? { id, version: n } : { id };
}

/**
 * prompt id → 引用它的處理方案名稱（依字母排序）。只看處理方案目前的版本與 stages.*.prompt；
 * 全域設定、頻道與影音層的引用看不到（刪除時後端的 409 used_by 會列出全部）。
 */
export function promptUsers(profiles: readonly Profile[]): Map<string, string[]> {
  const out = new Map<string, string[]>();
  for (const p of profiles) {
    const stages = isRecord(p.config.stages) ? p.config.stages : {};
    const ids = new Set<string>();
    for (const s of Object.values(stages)) {
      if (isRecord(s) && typeof s.prompt === "string") ids.add(parsePromptRef(s.prompt).id);
    }
    for (const id of ids) out.set(id, [...(out.get(id) ?? []), p.name]);
  }
  for (const names of out.values()) names.sort();
  return out;
}
