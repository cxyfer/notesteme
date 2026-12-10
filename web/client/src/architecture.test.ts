// 前端架構邊界測試（Layer 2）：
//   1. 頁面模組間禁止新增跨頁私有匯入（共用邏輯須抽至 src/components/ 或 web/shared/）；
//      既有歷史耦合列於單向棘輪基線，只減不增。
//   2. 核心基礎層（api / auth / events / shell / components / theme / i18n）禁止擴張不安全的 `as` 型別斷言。
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { describe, expect, it } from "vitest";

const srcRoot = path.dirname(fileURLToPath(import.meta.url));
const pagesRoot = path.join(srcRoot, "pages");

// 既有跨頁私有匯入基線（單向棘輪：禁止新增；清理後須同步刪減對應項目）。
const CROSS_PAGE_BASELINE = new Set<string>([
  "pages/hub/HubSection.tsx -> pages/settings/shared",
  "pages/hub/HubShareDialog.tsx -> pages/settings/shared",
  "pages/item/ItemPage.tsx -> pages/hub/HubOrigin",
  "pages/item/ItemPage.tsx -> pages/hub/HubShares",
  "pages/item/ItemPage.tsx -> pages/library/stageView",
  "pages/item/RerunDialog.tsx -> pages/library/filters",
  "pages/item/StagePanel.tsx -> pages/library/filters",
  "pages/item/StagePanel.tsx -> pages/library/stageView",
  "pages/item/actions.ts -> pages/SettingsPage",
  "pages/item/chunks.ts -> pages/library/stageView",
  "pages/item/data.ts -> pages/library/stageView",
  "pages/noteTemplates/NoteTemplateEditorPage.tsx -> pages/prompts/PromptCodeEditor",
  "pages/noteTemplates/NoteTemplateEditorPage.tsx -> pages/prompts/promptModel",
  "pages/noteTemplates/templateVars.ts -> pages/prompts/promptModel",
  "pages/overview/OverviewPage.tsx -> pages/costs/money",
  "pages/overview/OverviewPage.tsx -> pages/item/actions",
  "pages/overview/OverviewPage.tsx -> pages/library/LibraryRow",
  "pages/overview/OverviewPage.tsx -> pages/library/stageView",
  "pages/profiles/ProfileEditorPage.tsx -> pages/NotFoundPage",
  "pages/profiles/ProfileEditorPage.tsx -> pages/styles/styleModel",
  "pages/prompts/PromptEditorPage.tsx -> pages/NotFoundPage",
  "pages/prompts/PromptsPage.tsx -> pages/profiles/profileModel",
  "pages/queue/FailedTasks.tsx -> pages/library/LibraryRow",
  "pages/queue/QueuePage.tsx -> pages/library/LibraryRow",
  "pages/queue/QueuePage.tsx -> pages/library/filters",
  "pages/settings/BudgetSection.tsx -> pages/costs/money",
  "pages/settings/SystemSection.tsx -> pages/overview/overviewQuery",
  "pages/styles/StyleEditorPage.tsx -> pages/NotFoundPage",
]);

function walkSourceFiles(dir: string): string[] {
  const out: string[] = [];
  for (const ent of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, ent.name);
    if (ent.isDirectory()) {
      out.push(...walkSourceFiles(full));
    } else if (/\.(ts|tsx)$/.test(ent.name) && !ent.name.includes(".test.")) {
      out.push(full);
    }
  }
  return out;
}

const IMPORT_RE = /\bfrom\s+["']([^"']+)["']/g;

describe("前端架構與邊界棘輪", () => {
  it("pages/ 子目錄之間禁止新增跨頁私有匯入（單向棘輪）", () => {
    const seen = new Set<string>();
    const unexpected: string[] = [];

    for (const file of walkSourceFiles(pagesRoot)) {
      const relFromPages = path.relative(pagesRoot, file).split(path.sep).join("/");
      const top = relFromPages.split("/")[0];
      if (!top || !relFromPages.includes("/")) continue;

      const text = fs.readFileSync(file, "utf8");
      const srcRel = `pages/${relFromPages}`;
      for (const m of text.matchAll(IMPORT_RE)) {
        const spec = m[1];
        if (!spec || !spec.startsWith(".")) continue;
        const resolved = path.resolve(path.dirname(file), spec);
        const relTarget = path.relative(pagesRoot, resolved).split(path.sep).join("/");
        if (relTarget.startsWith("..")) continue;
        const targetTop = relTarget.split("/")[0];
        if (targetTop === top) continue;

        const edge = `${srcRel} -> pages/${relTarget}`;
        seen.add(edge);
        if (!CROSS_PAGE_BASELINE.has(edge)) {
          unexpected.push(edge);
        }
      }
    }

    const stale = [...CROSS_PAGE_BASELINE].filter((edge) => !seen.has(edge)).sort();
    expect(unexpected, "新增跨頁私有匯入，請將共用程式抽至 src/components/ 或 web/shared/").toEqual(
      [],
    );
    expect(stale, "CROSS_PAGE_BASELINE 有過期項目，請移除以鎖緊棘輪").toEqual([]);
  });

  it("核心基礎層不得新增不安全的 as 型別斷言", () => {
    const coreDirs = ["api", "auth", "events", "shell", "components", "theme", "i18n"];
    // 排除 import/export alias（例如 `import * as X`、`Foo as Bar`）與 `as const`
    const casts: string[] = [];
    for (const dir of coreDirs) {
      const fullDir = path.join(srcRoot, dir);
      if (!fs.existsSync(fullDir)) continue;
      for (const file of walkSourceFiles(fullDir)) {
        const lines = fs.readFileSync(file, "utf8").split("\n");
        lines.forEach((line, idx) => {
          const trimmed = line.trim();
          if (
            trimmed.startsWith("//") ||
            trimmed.startsWith("*") ||
            trimmed.startsWith("import ") ||
            trimmed.startsWith("export {") ||
            trimmed.startsWith("export type {")
          ) {
            return;
          }
          if (/\sas\s+(?!const\b)/.test(line)) {
            const rel = path.relative(srcRoot, file).split(path.sep).join("/");
            casts.push(`${rel}:${idx + 1}: ${trimmed}`);
          }
        });
      }
    }
    // 核心層既有必要斷言（JSON.parse<T>、EventListener、forwardRef 泛型、VirtualList items[i]、AssStylePreview 寬陣列）上限 14 處
    expect(
      casts.length,
      `核心基礎層型別斷言數超過上限（${casts.length} > 14）：\n${casts.join("\n")}`,
    ).toBeLessThanOrEqual(14);
  });
});
