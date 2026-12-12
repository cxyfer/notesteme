// web/shared 純函式的單元與邊界測試（markdown、diff、glassContrast、loginGlow）。
import type { PointerEvent } from "react";
import { describe, expect, it } from "vitest";

import { diffChars, hasChanges } from "@shared";
import { contrastRatio, glassContrastCases } from "@shared/glassContrast";
import { followGlassGlow, resetGlassGlow } from "@shared/loginGlow";
import { parseInline, parseMarkdown, stripFrontmatter } from "@shared/notes/markdown";

describe("web/shared/diff：邊界與重建不變量", () => {
  it("單側空字串與純前後綴變動都能精準還原原文與新文", () => {
    for (const [before, after] of [
      ["", "hello"],
      ["hello", ""],
      ["prefix-old-suffix", "prefix-new-suffix"],
      ["👩‍💻開發", "👨‍💻開發"],
    ] as const) {
      const parts = diffChars(before, after);
      const rebuiltBefore = parts
        .filter((p) => p.type !== "ins")
        .map((p) => p.text)
        .join("");
      const rebuiltAfter = parts
        .filter((p) => p.type !== "del")
        .map((p) => p.text)
        .join("");
      expect(rebuiltBefore).toBe(before);
      expect(rebuiltAfter).toBe(after);
      expect(hasChanges(parts)).toBe(before !== after);
    }
  });

  it("超過 MAX_CELLS 時降級為整段 del+ins，仍保留前後綴並可還原", () => {
    const before = "PRE:" + "a".repeat(2100) + ":SUF";
    const after = "PRE:" + "b".repeat(2100) + ":SUF";
    const parts = diffChars(before, after);
    expect(parts).toEqual([
      { type: "eq", text: "PRE:" },
      { type: "del", text: "a".repeat(2100) },
      { type: "ins", text: "b".repeat(2100) },
      { type: "eq", text: ":SUF" },
    ]);
  });
});

describe("web/shared/glassContrast：對比數學與錯誤檢查", () => {
  it("黑白對比為 21:1、同色為 1:1、交換順序結果相同", () => {
    expect(contrastRatio([0, 0, 0], [255, 255, 255])).toBeCloseTo(21, 5);
    expect(contrastRatio([255, 255, 255], [0, 0, 0])).toBeCloseTo(21, 5);
    expect(contrastRatio([120, 80, 40], [120, 80, 40])).toBeCloseTo(1, 5);
    expect(contrastRatio([12, 34, 56], [200, 180, 160])).toBeCloseTo(
      contrastRatio([200, 180, 160], [12, 34, 56]),
      10,
    );
  });

  it("缺少必要 token 或出現未模擬 backdrop-filter 時立即拋錯", () => {
    expect(() => glassContrastCases("", ".login {}", "")).toThrow(/玻璃 token/);
    const minimalTokens = [
      "--color-ink: #111111;",
      "--color-sheet: #ffffff;",
      "--color-paper: #eeeeee;",
      "--color-cue: #ffcc00;",
      "--color-panel: #1a1a1a;",
    ].join("\n");
    const minimalBase = `.login {
      --glass-fill: light-dark(rgb(255 255 255 / 0.8), rgb(20 20 20 / 0.8));
      --glass-control: light-dark(rgb(255 255 255 / 0.5), rgb(30 30 30 / 0.5));
      --glass-edge: light-dark(#111111, #eeeeee);
      --glass-glow: light-dark(rgb(255 255 255 / 0.1), rgb(255 255 255 / 0.1));
      --on-glass-secondary: light-dark(#222222, #dddddd);
      --on-glass-failed: light-dark(#990000, #ff8888);
    }`;
    expect(() =>
      glassContrastCases(minimalTokens, minimalBase, "backdrop-filter: blur(8px) invert(1);"),
    ).toThrow(/未模擬的濾鏡/);
    expect(() =>
      glassContrastCases(
        minimalTokens,
        minimalBase,
        "-webkit-backdrop-filter: blur(4px);\nbackdrop-filter: blur(8px);",
      ),
    ).toThrow(/backdrop-filter 不一致/);
  });
});

describe("web/shared/loginGlow：指標柔光追蹤與觸控略過", () => {
  const makeEvent = (pointerType: string, clientX: number, clientY: number) => {
    const el = document.createElement("div");
    el.getBoundingClientRect = () =>
      ({
        left: 100,
        top: 50,
        right: 300,
        bottom: 250,
        width: 200,
        height: 200,
        x: 100,
        y: 50,
        toJSON: () => ({}),
      }) satisfies DOMRect;
    const evt = {
      pointerType,
      clientX,
      clientY,
      currentTarget: el,
    } as unknown as PointerEvent<HTMLElement>;
    return { el, evt };
  };

  it("滑鼠移動寫入座標與不透明度，離開時降回 0.45", () => {
    const { el, evt } = makeEvent("mouse", 142.4, 88.6);
    followGlassGlow(evt);
    expect(el.style.getPropertyValue("--glow-x")).toBe("42px");
    expect(el.style.getPropertyValue("--glow-y")).toBe("39px");
    expect(el.style.getPropertyValue("--glow-opacity")).toBe("1");
    resetGlassGlow(evt);
    expect(el.style.getPropertyValue("--glow-opacity")).toBe("0.45");
  });

  it("觸控事件不寫入 CSS 變數", () => {
    const { el, evt } = makeEvent("touch", 150, 100);
    followGlassGlow(evt);
    resetGlassGlow(evt);
    expect(el.style.getPropertyValue("--glow-x")).toBe("");
    expect(el.style.getPropertyValue("--glow-opacity")).toBe("");
  });
});

describe("web/shared/notes/markdown：遞迴深度與語法邊界", () => {
  it("深層巢狀引用與行內語法會安全停止遞迴而不堆疊溢位", () => {
    const deepQuote = `${"> ".repeat(15)}文字`;
    const blocks = parseMarkdown(deepQuote);
    expect(blocks.length).toBeGreaterThan(0);

    const deepInline = `${"**".repeat(12)}core${"**".repeat(12)}`;
    const nodes = parseInline(deepInline);
    expect(nodes.length).toBeGreaterThan(0);
  });

  it("支援 ~~~ 程式碼區塊、hr、引用與 callout 預設標題、以及保留非 frontmatter", () => {
    expect(stripFrontmatter("---\n未閉合的開頭")).toBe("---\n未閉合的開頭");
    const blocks = parseMarkdown(
      [
        "~~~ts",
        "const x = 1;",
        "~~~",
        "",
        "---",
        "",
        "> 一般引用",
        "",
        "> [!TIP]",
        "> 提示內容",
        "",
        "1. 第一點",
        "2. 第二點",
      ].join("\n"),
    );
    expect(blocks.map((b) => b.t)).toEqual(["code", "hr", "quote", "callout", "list"]);
    expect(blocks[3]).toEqual({
      t: "callout",
      kind: "tip",
      title: [{ t: "text", v: "TIP" }],
      blocks: [{ t: "para", c: [{ t: "text", v: "提示內容" }] }],
    });
    expect(blocks[4]).toMatchObject({ t: "list", ordered: true });
  });
});
