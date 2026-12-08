// NFR-A11Y-3：prefers-reduced-motion 時沒有進行中的動畫與轉場；狀態不只靠顏色（形狀＋文字）；時間帶有文字版本。
// 灰階的「觀感」與螢幕閱讀器的朗讀仍是人工（docs/manual-acceptance.md 第 6 節）；這裡對 DOM 斷言形狀與文字，
// 並附上灰階截圖供人工對照。
import type { Page } from "@playwright/test";

import { expect, test, waitReady } from "./support/test";

/**
 * 目前還在跑（running）的動畫與轉場。reduce 時 base.css 把長度縮成 0.01ms，虛擬列表每次改樣式都會產生這種轉場，
 * 到下一個 frame 前仍是 running；總長 activeDuration（長度×次數）超過 1ms 的才算，無限重複的仍抓得到。
 */
async function running(page: Page) {
  return page.evaluate(() =>
    document
      .getAnimations()
      .filter(
        (a) =>
          a.playState === "running" &&
          Number(a.effect?.getComputedTiming().activeDuration ?? 0) > 1,
      )
      .map((a) => {
        const e = a.effect as KeyframeEffect | null;
        const t = e?.target as Element | null;
        const name =
          (a as CSSAnimation).animationName ?? (a as CSSTransition).transitionProperty ?? "";
        return `${a.constructor.name}(${name}) on ${t?.tagName.toLowerCase()}.${t?.getAttribute("class")?.split(" ")[0] ?? ""}`;
      }),
  );
}

/**
 * 在操作開始前就監看頁面上出現的 running 動畫（activeDuration > 1ms）：
 * drawer-in 只有 200ms，若等 keyboard.press("n") 來回結束才進 evaluate，在負載高的 Firefox／WebKit 上可能錯過整段動畫。
 */
async function startMotionObserver(page: Page) {
  await page.evaluate(() => {
    const w = window as unknown as {
      __motionProbe?: {
        found: Set<string>;
        sample: () => void;
        onChange: (() => void) | null;
        cleanup: () => void;
      };
    };
    w.__motionProbe?.cleanup();
    const found = new Set<string>();
    let raf = 0;
    let active = true;
    const probe = {
      found,
      sample: () => {},
      onChange: null as (() => void) | null,
      cleanup: () => {},
    };
    const sample = () => {
      const prevSize = found.size;
      for (const a of document.getAnimations()) {
        const timing = a.effect?.getComputedTiming();
        if (a.playState === "running" && Number(timing?.activeDuration ?? 0) > 1) {
          const t = (a.effect as KeyframeEffect | null)?.target as Element | null;
          found.add(`${a.constructor.name} on ${t?.getAttribute("class")?.split(" ")[0] ?? ""}`);
        }
      }
      if (found.size > prevSize) probe.onChange?.();
    };
    const onEvent = () => sample();
    const tick = () => {
      if (!active) return;
      sample();
      raf = requestAnimationFrame(tick);
    };
    probe.sample = sample;
    probe.cleanup = () => {
      active = false;
      if (raf) cancelAnimationFrame(raf);
      document.removeEventListener("animationstart", onEvent, true);
      document.removeEventListener("transitionstart", onEvent, true);
      delete w.__motionProbe;
    };
    w.__motionProbe = probe;
    document.addEventListener("animationstart", onEvent, true);
    document.addEventListener("transitionstart", onEvent, true);
    raf = requestAnimationFrame(tick);
  });
}

/** 結束監看並回傳期間觀測到的動畫清單；stopOnFirst 為 true 時一抓到就提前結束。 */
async function collectMotionObserver(
  page: Page,
  opts: { durationMs: number; stopOnFirst?: boolean },
) {
  return page.evaluate(
    ({ durationMs, stopOnFirst }) =>
      new Promise<string[]>((resolve) => {
        const w = window as unknown as {
          __motionProbe?: {
            found: Set<string>;
            sample: () => void;
            onChange: (() => void) | null;
            cleanup: () => void;
          };
        };
        const probe = w.__motionProbe;
        if (!probe) {
          resolve([]);
          return;
        }
        probe.sample();
        if (stopOnFirst && probe.found.size > 0) {
          const out = [...probe.found];
          probe.cleanup();
          resolve(out);
          return;
        }
        const done = () => {
          clearTimeout(timer);
          probe.onChange = null;
          const out = [...probe.found];
          probe.cleanup();
          resolve(out);
        };
        if (stopOnFirst) {
          probe.onChange = () => {
            if (probe.found.size > 0) done();
          };
        }
        const timer = setTimeout(done, durationMs);
      }),
    opts,
  );
}

/** 開抽屜、開對話框：會產生進場轉場的操作 */
async function openOverlays(page: Page) {
  await page.keyboard.press("n");
  await expect(page.getByRole("dialog", { name: "新增" })).toBeVisible();
}

test.describe("NFR-A11Y-3 reduced-motion", () => {
  test("對照組：沒有 reduce 時，打開抽屜有進場動畫（確認下一個測試不是空轉）", async ({ page }) => {
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await page.goto("/library");
    await waitReady(page, "媒體庫");
    await startMotionObserver(page);
    await openOverlays(page);
    const seen = await collectMotionObserver(page, { durationMs: 1000, stopOnFirst: true });
    expect(seen.length, "沒有 reduce 時抽屜沒有任何動畫：檢查方式失效").toBeGreaterThan(0);
  });

  for (const [name, path, heading] of [
    ["媒體庫", "/library", "媒體庫"],
    ["佇列", "/queue", "佇列"],
    ["總覽", "/", "總覽"],
  ] as const) {
    test(`reduce：${name} 載入後與打開抽屜後都沒有進行中的動畫`, async ({ page }) => {
      await page.emulateMedia({ reducedMotion: "reduce" });
      await page.goto(path);
      await waitReady(page, heading);
      // 動畫被縮成 0.01ms 一次：給一個 frame 結束
      await page.waitForTimeout(100);
      expect(await running(page)).toEqual([]);
      await startMotionObserver(page);
      await openOverlays(page);
      const during = await collectMotionObserver(page, { durationMs: 400 });
      expect(during, `reduce 時仍有動畫：${during.join("、")}`).toEqual([]);
    });
  }

  test("reduce：影音詳情（時間帶、字幕句、spinner）沒有進行中的動畫", async ({ page, env }) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.goto(`/items/${env.noteItem}`);
    await waitReady(page, /^Video 1 about/);
    await page.waitForTimeout(100);
    expect(await running(page)).toEqual([]);
  });
});

test.describe("NFR-A11Y-3 狀態不只靠顏色", () => {
  test("每個狀態標籤都有圖示形狀與文字，不同狀態的形狀不同；時間帶有文字版本", async ({
    page,
    env,
  }, info) => {
    const shapes = new Map<string, Set<string>>();
    const problems: string[] = [];
    for (const path of ["/library", `/items/${env.failedItems[0]}?tab=stages`]) {
      await page.goto(path);
      await waitReady(page, path === "/library" ? "媒體庫" : /^Video \d+ about/);
      const badges = await page.locator(".status").evaluateAll((els) =>
        els.map((el) => ({
          status: el.getAttribute("data-status") ?? "",
          text: (el.textContent ?? "").trim(),
          icon: el.querySelector("svg")?.innerHTML.replace(/\s+/g, "") ?? "",
        })),
      );
      expect(badges.length, `${path} 沒有狀態標籤`).toBeGreaterThan(0);
      for (const b of badges) {
        if (!b.text) problems.push(`${path}：${b.status} 沒有文字`);
        if (!b.icon) problems.push(`${path}：${b.status} 沒有圖示形狀`);
        shapes.set(b.status, (shapes.get(b.status) ?? new Set()).add(b.icon));
      }
      // 時間帶（精簡版 role=img、完整版 role=slider）都有文字
      const bands = await page
        .locator("main [role=img], main [role=slider]")
        .evaluateAll((els) =>
          els.map((e) => e.getAttribute("aria-label") ?? e.getAttribute("aria-valuetext") ?? ""),
        );
      for (const label of bands) if (!label.trim()) problems.push(`${path}：時間帶沒有文字版本`);
      // 灰階截圖：人工對照用（design-language §6.4 的形狀在灰階下仍分得出）
      await page.addStyleTag({ content: "html { filter: grayscale(1) }" });
      await info.attach(`grayscale-${path.replace(/\W+/g, "_")}.png`, {
        body: await page.screenshot(),
        contentType: "image/png",
      });
    }
    // 不同狀態不共用同一個形狀
    const owner = new Map<string, string>();
    for (const [status, icons] of shapes) {
      for (const icon of icons) {
        const other = owner.get(icon);
        if (other && other !== status) problems.push(`狀態 ${other} 與 ${status} 的圖示形狀相同`);
        owner.set(icon, status);
      }
    }
    expect(shapes.size, "只看到一種狀態，檢查不出差異").toBeGreaterThan(1);
    expect(problems, problems.join("\n")).toEqual([]);
  });
});
