// 重新驗證 design-language.md §3.3 的對比表（WCAG 2.2 AA）。jsdom 不會排版，axe 的 color-contrast 規則
// 無法執行，所以直接從 tokens.css 讀出原色計算。
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

import { glassContrastCases } from "@shared/glassContrast";

// vitest 的工作目錄是 web/client。
const css = readFileSync("src/styles/tokens.css", "utf8");
const color = (name: string) => {
  const m = new RegExp(`--color-${name}:\\s*(#[0-9a-f]{6})`, "i").exec(css);
  if (!m) throw new Error(`tokens.css 沒有 --color-${name}`);
  return m[1]!;
};

function luminance(hex: string) {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255;
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
  });
  return 0.2126 * r! + 0.7152 * g! + 0.0722 * b!;
}
function contrast(a: string, b: string) {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p);
  return (x! + 0.05) / (y! + 0.05);
}

describe("token 對比", () => {
  // [前景, 背景, 最低對比]：文字 4.5:1；焦點框等非文字元件 3:1。
  it.each([
    ["ink", "sheet", 4.5],
    ["ink", "opal", 4.5],
    ["pewter", "sheet", 4.5],
    ["pewter", "opal", 4.5],
    ["signal", "sheet", 4.5],
    ["signal", "opal", 4.5], // 頁面背景就是 Opal（瀏覽器 e2e 的 axe 找到 4.2:1）
    ["fault", "sheet", 4.5],
    ["fault", "opal", 4.5], // 危險按鈕直接放在頁面上（4.4:1）
    ["ink", "cue", 4.5],
    ["sheet", "ink", 4.5], // 主要按鈕與 toast 的文字
    ["paper", "booth", 4.5],
    ["paper", "panel", 4.5],
    ["pewter-dim", "panel", 4.5],
    ["signal-lit", "panel", 4.5],
    ["fault-lit", "panel", 4.5],
    ["signal-lit", "booth", 4.5],
    ["fault-lit", "booth", 4.5],
    ["pewter-dim", "booth", 4.5],
    ["booth", "paper", 4.5], // 深色主題的主要按鈕
    ["cue", "booth", 3], // 深色主題的焦點框
    ["ink", "opal", 3], // 淺色主題的焦點框
  ])("%s 於 %s ≥ %s", (fg, bg, min) => {
    expect(contrast(color(fg), color(bg))).toBeGreaterThanOrEqual(min);
  });

  it("Cue 於 Opal 不足 3:1（規則：淺色主題的黃色記號一律加 Ink 邊）", () => {
    expect(contrast(color("cue"), color("opal"))).toBeLessThan(3);
  });

  it("佇列名額的空位（--slot-idle，半透明）疊在 Sheet／Panel 上 ≥ 3:1", () => {
    const m =
      /--slot-idle:\s*light-dark\(rgb\((\d+) (\d+) (\d+) \/ ([\d.]+)\),\s*rgb\((\d+) (\d+) (\d+) \/ ([\d.]+)\)\)/.exec(
        css,
      );
    if (!m) throw new Error("tokens.css 沒有 --slot-idle");
    const v = m.slice(1).map(Number);
    const blend = (rgb: number[], a: number, bg: string) =>
      "#" +
      rgb
        .map((c, i) => Math.round(a * c + (1 - a) * parseInt(bg.slice(1 + i * 2, 3 + i * 2), 16)))
        .map((c) => c.toString(16).padStart(2, "0"))
        .join("");
    const light = blend(v.slice(0, 3), v[3]!, color("sheet"));
    const dark = blend(v.slice(4, 7), v[7]!, color("panel"));
    expect(contrast(light, color("sheet"))).toBeGreaterThanOrEqual(3);
    expect(contrast(dark, color("panel"))).toBeGreaterThanOrEqual(3);
  });
});

describe("登入頁的玻璃（pages.md §13，web/shared/src/login-glass.css）", () => {
  // 玻璃疊在背景時間帶最壞的顏色上（淺色 Ink、深色 Paper／Cue），算法見 web/shared/src/glassContrast.ts
  const { cases } = glassContrastCases(
    css,
    readFileSync("src/styles/base.css", "utf8"),
    readFileSync("../shared/src/login-glass.css", "utf8"),
  );
  it.each(cases)("$theme：$what = $ratio（≥ $min）", ({ ratio, min }) => {
    expect(ratio).toBeGreaterThanOrEqual(min);
  });
});
