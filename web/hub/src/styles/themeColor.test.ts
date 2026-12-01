// 瀏覽器介面的顏色（index.html 的 theme-color）＝頁面背景 --surface-app（tokens.css 的 Opal／Booth）。
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";

// vitest 的工作目錄是 web/hub（Hub 的配色和 Client 不同）
const html = readFileSync("index.html", "utf8");
const css = readFileSync("src/styles/tokens.css", "utf8");
const color = (name: string) => {
  const m = new RegExp(`--color-${name}:\\s*(#[0-9a-f]{6})`, "i").exec(css);
  if (!m) throw new Error(`tokens.css 沒有 --color-${name}`);
  return m[1]!.toLowerCase();
};

/** media → content */
function themeColors(): Record<string, string> {
  const out: Record<string, string> = {};
  for (const m of html.matchAll(/<meta\s([^>]*name="theme-color"[^>]*)>/g)) {
    const media = /media="([^"]*)"/.exec(m[1]!)?.[1] ?? "";
    out[media] = (/content="([^"]*)"/.exec(m[1]!)?.[1] ?? "").toLowerCase();
  }
  return out;
}

describe("index.html 的 theme-color", () => {
  it("淺色是 Opal、深色是 Booth（和 --surface-app 相同）", () => {
    const tc = themeColors();
    expect(tc["(prefers-color-scheme: light)"]).toBe(color("opal"));
    expect(tc["(prefers-color-scheme: dark)"]).toBe(color("booth"));
  });
});
