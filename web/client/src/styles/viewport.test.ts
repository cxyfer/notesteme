// 整頁高度的視窗單位：100vh 在手機上是網址列收起時的高度（內容不多也會捲動、對話框底部被遮住）。
// 每個 100vh 的宣告後面要緊接同一個屬性的 dvh／svh（100vh 留作舊瀏覽器的 fallback）；反過來，
// 100dvh／100svh 前面也要有 100vh 的 fallback。jsdom 不套用樣式表，所以直接讀 CSS。
import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";

// vitest 的工作目錄是 web/client
function cssFiles(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) =>
    e.isDirectory()
      ? cssFiles(join(dir, e.name))
      : e.name.endsWith(".css")
        ? [join(dir, e.name)]
        : [],
  );
}

/** 每條規則的宣告（[屬性, 值]），依出現順序 */
function blocks(css: string): [string, string][][] {
  const out: [string, string][][] = [];
  for (const m of css.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/\{([^{}]*)\}/g)) {
    out.push(
      m[1]!
        .split(";")
        .map((d) => d.trim())
        .filter((d) => d.includes(":"))
        .map((d) => {
          const i = d.indexOf(":");
          return [d.slice(0, i).trim(), d.slice(i + 1).trim()] as [string, string];
        }),
    );
  }
  return out;
}

const NEW_UNIT = /\b100[ds]vh\b/;

describe("視窗高度單位（100vh 後接 dvh／svh）", () => {
  const files = cssFiles("src");
  it.each(files)("%s", (file) => {
    for (const decls of blocks(readFileSync(file, "utf8"))) {
      decls.forEach(([prop, value], i) => {
        if (/\b100vh\b/.test(value)) {
          const next = decls[i + 1];
          expect(next?.[0], `${prop}: ${value} 後面要有同屬性的 dvh／svh`).toBe(prop);
          expect(next?.[1]).toMatch(NEW_UNIT);
        }
        if (NEW_UNIT.test(value)) {
          const prev = decls[i - 1];
          expect(prev?.[0], `${prop}: ${value} 前面要有 100vh 的 fallback`).toBe(prop);
          expect(prev?.[1]).toMatch(/\b100vh\b/);
        }
      });
    }
  });

  it("base.css：整頁的最小高度用 svh（捲動時不重排），sticky 側欄用 dvh", () => {
    const css = readFileSync("src/styles/base.css", "utf8").replace(/\/\*[\s\S]*?\*\//g, "");
    expect(css).toMatch(/\.app\s*\{[^}]*min-height:\s*100svh/);
    expect(css).toMatch(/\.login\s*\{[^}]*min-height:\s*100svh/);
    expect(css).toMatch(/\.nav\s*\{[^}]*height:\s*100dvh/);
  });
});
