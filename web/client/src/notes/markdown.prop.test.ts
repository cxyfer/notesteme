// web/shared/src/notes/markdown.ts 的屬性測試（fast-check）：
// 驗證對任意不可信輸入，safeHref 與 parseMarkdown 永不放行危險 scheme（NFR-SEC-2）且不崩潰。
import * as fc from "fast-check";
import { describe, expect, it } from "vitest";

import {
  parseInline,
  parseMarkdown,
  safeHref,
  type Block,
  type Inline,
} from "@shared/notes/markdown";

function collectLinksFromInlines(nodes: readonly Inline[], out: string[]): void {
  for (const n of nodes) {
    if (n.t === "link") {
      out.push(n.href);
      collectLinksFromInlines(n.c, out);
    } else if (n.t === "strong" || n.t === "em") {
      collectLinksFromInlines(n.c, out);
    }
  }
}

function collectLinksFromBlocks(blocks: readonly Block[], out: string[]): void {
  for (const b of blocks) {
    switch (b.t) {
      case "heading":
      case "para":
        collectLinksFromInlines(b.c, out);
        break;
      case "list":
        for (const item of b.items) collectLinksFromInlines(item, out);
        break;
      case "quote":
        collectLinksFromBlocks(b.blocks, out);
        break;
      case "callout":
        collectLinksFromInlines(b.title, out);
        collectLinksFromBlocks(b.blocks, out);
        break;
      case "table":
        for (const cell of b.head) collectLinksFromInlines(cell, out);
        for (const row of b.rows) for (const cell of row) collectLinksFromInlines(cell, out);
        break;
      case "code":
      case "embed":
      case "hr":
        break;
    }
  }
}

function assertSafeHrefOutput(res: string | undefined): void {
  if (res === undefined) return;
  expect(res.includes("\\")).toBe(false);
  // eslint-disable-next-line no-control-regex
  expect(/[\u0000-\u0020\u007f-\u009f\u2028\u2029]/.test(res)).toBe(false);
  const isSitePath = res.startsWith("/") && !res.startsWith("//");
  const isHttp = res.startsWith("http://") || res.startsWith("https://");
  expect(isSitePath || isHttp).toBe(true);
}

describe("Markdown 安全解析 property (fast-check)", () => {
  it("safeHref 對任意字串僅放行 http/https 或安全站內路徑，且具冪等性", () => {
    fc.assert(
      fc.property(fc.string({ maxLength: 120 }), (raw) => {
        const res = safeHref(raw);
        assertSafeHrefOutput(res);
        if (res !== undefined) {
          expect(safeHref(res)).toBe(res);
        }
      }),
      { numRuns: 400 },
    );
  });

  it("safeHref 永遠拒絕帶危險 scheme 或控制字元混淆的 URL", () => {
    const dangerousScheme = fc.constantFrom(
      "javascript:",
      "JAVASCRIPT:",
      "JaVaScRiPt:",
      "vbscript:",
      "data:",
      "file:",
      "mailto:",
      "obsidian:",
      "blob:",
      "//",
      "/\\",
      "\\/",
    );
    const controlPad = fc.constantFrom("", " ", "\t", "\n", "\r", "\u0000", "\u007f");
    fc.assert(
      fc.property(
        controlPad,
        dangerousScheme,
        controlPad,
        fc.string({ maxLength: 40 }),
        (pre, scheme, mid, rest) => {
          const url = `${pre}${scheme.slice(0, 2)}${mid}${scheme.slice(2)}${rest}`;
          expect(safeHref(url)).toBeUndefined();
        },
      ),
      { numRuns: 300 },
    );
  });

  it("parseMarkdown 與 parseInline 對任意輸入不崩潰，所有連結節點必通過 safeHref", () => {
    const token = fc.oneof(
      fc.string({ maxLength: 30 }),
      fc.constantFrom(
        "# ",
        "> ",
        "> [!NOTE] ",
        "```\n",
        "~~~\n",
        "| a | b |\n| - | - |\n| 1 | 2 |\n",
        "[x](javascript:alert(1))",
        "[ok](https://example.test/a)",
        "[site](/items/1)",
        "![img](https://evil.test/x.png)",
        "**",
        "*",
        "__",
        "_",
        "`",
        "[[wiki|alias]]",
        "![[embed]]",
        "---",
        "\n",
      ),
    );
    fc.assert(
      fc.property(fc.array(token, { maxLength: 20 }), (parts) => {
        const md = parts.join("");
        const blocks = parseMarkdown(md);
        const links: string[] = [];
        collectLinksFromBlocks(blocks, links);
        for (const href of links) {
          assertSafeHrefOutput(href);
          expect(safeHref(href)).toBe(href);
        }

        const inlines = parseInline(md);
        const inlineLinks: string[] = [];
        collectLinksFromInlines(inlines, inlineLinks);
        for (const href of inlineLinks) {
          assertSafeHrefOutput(href);
          expect(safeHref(href)).toBe(href);
        }
      }),
      { numRuns: 250 },
    );
  });
});
