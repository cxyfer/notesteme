// 佇列的並行名額量條（docs/ui/pages.md §6）：jsdom 不套用樣式表，所以直接讀 item.css 的規則斷言。
// 1:1 的空心方格看起來像缺字的 □，改成扁長條；顏色與尺寸只用 token。
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

const css = readFileSync("src/styles/item.css", "utf8").replace(/\/\*[\s\S]*?\*\//g, "");

/** 回傳選擇器清單完全相同的那條規則的宣告 */
function rule(selectors: string): Record<string, string> {
  const want = selectors.split(",").map((s) => s.trim());
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    const sel = m[1]!.split(",").map((s) => s.trim());
    if (sel.length === want.length && sel.every((s, i) => s === want[i])) {
      const decl: Record<string, string> = {};
      for (const d of m[2]!.split(";")) {
        const i = d.indexOf(":");
        if (i > 0) decl[d.slice(0, i).trim()] = d.slice(i + 1).trim();
      }
      return decl;
    }
  }
  throw new Error(`item.css 沒有 ${selectors}`);
}

describe("佇列的名額量條（.lane__slot）", () => {
  it("空位是淡色半高的段，沒有描邊", () => {
    const r = rule(".lane__slot");
    expect(r["border"]).toBeUndefined();
    expect(r["width"]).toBeUndefined();
    expect(r["background"]).toBe("var(--density-fill)");
    expect(r["block-size"]).toBe("var(--space-1)");
    expect(r["border-radius"]).toBe("var(--radius-mark)");
  });

  it("使用中是實心滿高", () => {
    const r = rule(".lane__slot[data-used]");
    expect(r["background"]).toBe("var(--state-done)");
    expect(r["block-size"]).toBe("var(--space-2)");
  });

  it("量條固定寬度（用 --space-* 算），.lane__* 規則沒有 px 字面值", () => {
    expect(rule(".lane__slots")["inline-size"]).toMatch(/var\(--space-\d+\)/);
    for (const m of css.matchAll(/(\.lane__[^{}]*)\{([^}]*)\}/g)) {
      expect(m[2], m[1]).not.toMatch(/\d+(\.\d+)?px/);
    }
  });
});
