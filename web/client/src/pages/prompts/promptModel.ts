// Prompt 庫的模型：類型分組、可用變數與變數檢查（與後端 internal/prompts 的規則一致）。
import type { components } from "../../api/schema";

export type PromptSummary = components["schemas"]["PromptSummary"];
export type PromptVersion = components["schemas"]["PromptVersionBody"];

/** 列表的分組（pages.md §7：斷句、校正、翻譯、選圖、筆記；其他類型與不認得的類型歸入「其他」）。 */
export const PROMPT_GROUPS = [
  "segment",
  "correct",
  "translate",
  "proofread",
  "frames",
  "note",
  "other",
] as const;
export type PromptGroup = (typeof PROMPT_GROUPS)[number];

/** kind → 分組。後端的 kind：summary、chapters、segment、correct、translate、frames.select、note（M3 另有 frames、note_map）。 */
export function groupOf(kind: string): PromptGroup {
  switch (kind) {
    case "segment":
    case "correct":
    case "translate":
    case "proofread":
      return kind;
    case "frames":
    case "frames.select":
      return "frames";
    case "note":
    case "note_map":
      return "note";
    default:
      return "other";
  }
}

/** 建立 prompt 時可選的類型（internal/prompts.Kinds）。 */
export const PROMPT_KINDS = [
  "segment",
  "correct",
  "translate",
  "proofread",
  "frames.select",
  "note",
  "summary",
  "chapters",
] as const;

/** 支援試跑與輸出比較的提示詞類型（PRM-R6、R7）。 */
export const PLAYGROUND_KINDS = ["segment", "correct", "translate", "proofread"] as const;

export function supportsPlayground(kind: string): boolean {
  return (PLAYGROUND_KINDS as readonly string[]).includes(kind);
}

/** 需要或支援選填目標語言（target_lang）的提示詞類型。 */
export function supportsTargetLang(kind: string): boolean {
  return kind === "translate" || kind === "proofread";
}

export {
  PROMPT_VARIABLES,
  scanVariables,
  type VarIssue,
  type VarToken,
} from "../../lib/templateEditor/vars";

/** id 規則（CreatePromptInputBody）：小寫英文字母、數字、「.」與「-」。 */
export function validPromptId(id: string) {
  return /^[a-z0-9][a-z0-9.-]*$/.test(id) && id.length <= 64;
}
