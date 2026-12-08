// NFR-A11Y-1、A11Y-2（目標 24×24px）與 NFR-CMP-2：每個頁面（src/test/a11yRoutes.ts）在三個引擎、三種寬度、
// 淺色與深色主題下跑完整的 axe（含 color-contrast、target-size），沒有 serious／critical。
// 同一次載入也截圖（design-language §9 的里程碑截圖對照；只在 Chromium、NOTESTEME_E2E_SHOTS=1 時）。
import { mkdirSync } from "node:fs";
import path from "node:path";

import type { Page, TestInfo } from "@playwright/test";

import { axeCheck, type AxeContext } from "./support/axe";
import { e2eRoutes, slug, unmappedFixtureRoutes } from "./support/routes";
import { outDir } from "./support/server";
import { expect, settleTransitions, test, waitReady } from "./support/test";

export const WIDTHS = [
  { width: 375, height: 667 },
  { width: 768, height: 1024 },
  { width: 1280, height: 800 },
] as const;

const shots = process.env.NOTESTEME_E2E_SHOTS === "1";

/**
 * 引擎限制（docs/ui/README.md 10.32 第 12 點）：Playwright 的 Firefox 159 在 axe 4.14 執行中，內容程序會 SIGSEGV
 * （Page crashed）。和規則、注入方式、等待方式都無關：`/add` 每次都崩潰，其他頁面零星（`/subscriptions/{id}` 約 1～2 成）。
 * 只針對這個錯誤，在新分頁做同樣的載入與檢查，最多 3 次，每次記在 annotation；3 次都崩潰才以具名的 fixme 標出
 * （同一頁仍由 Chromium 與 WebKit 以完整規則檢查）。其他錯誤照常失敗。不加排除規則。
 */
const FIREFOX_CRASH_ATTEMPTS = 3;

/**
 * 跑一次 axe；遇到 Firefox 159 的內容程序 SIGSEGV（Page crashed）時在新分頁重現狀態並重試，
 * 最多 FIREFOX_CRASH_ATTEMPTS 次，仍崩潰才標為具名 fixme（見上方 FIREFOX_CRASH_ATTEMPTS 說明）。
 */
async function axeCheckWithFirefoxRecovery(
  current: Page,
  info: TestInfo,
  ctx: AxeContext,
  recover: (fresh: Page) => Promise<void>,
): Promise<{ page: Page; report: string }> {
  let page = current;
  for (let attempt = 1; ; attempt++) {
    try {
      const report = await axeCheck(page, info, ctx);
      return { page, report };
    } catch (e) {
      const crashed = info.project.name === "firefox" && /Page crashed/.test(String(e));
      if (!crashed) throw e;
      info.annotations.push({
        type: "firefox-content-crash",
        description: `${ctx.route} ${ctx.width}px ${ctx.theme}：第 ${attempt} 次 axe 執行中 Page crashed`,
      });
      test.fixme(
        attempt >= FIREFOX_CRASH_ATTEMPTS,
        `Firefox 的內容程序在 axe 執行中連續 ${attempt} 次 SIGSEGV（引擎問題，docs/ui/README.md 10.32 第 12 點）；這一頁由 Chromium 與 WebKit 檢查`,
      );
      page = await page.context().newPage();
      await recover(page);
      await settleTransitions(page);
    }
  }
}

test("a11yRoutes 每一條帶 fixture ID 的路由都對應到真資料", ({ env }) => {
  expect(unmappedFixtureRoutes(env)).toEqual([]);
});

for (const route of e2eRoutes()) {
  test.describe(`頁面 ${route.source}`, () => {
    if (!route.auth) test.use({ storageState: { cookies: [], origins: [] } });
    for (const vp of WIDTHS) {
      test(`axe ${vp.width}px 淺色與深色`, async ({ page, env }, info) => {
        const r = route.at(env);
        const load = async (p: Page, theme: "light" | "dark") => {
          await p.setViewportSize(vp);
          await p.emulateMedia({ colorScheme: theme });
          await p.goto(r.path);
          await waitReady(p, r.heading, r.ready, r.dialog);
        };
        await load(page, "light");
        let current = page;
        const reports: string[] = [];
        // NFR-RWD-1：任何寬度都沒有整頁的水平捲軸（寬表格在自己的捲動區裡捲）
        const overflow = await current.evaluate(() => {
          const extra = document.documentElement.scrollWidth - window.innerWidth;
          if (extra <= 0) return null;
          // 超出視窗的元素裡，最外層的那些（沒有同樣超出的父元素）
          const all = [...document.querySelectorAll<HTMLElement>("body *")].filter(
            (e) => e.getBoundingClientRect().right > window.innerWidth + 1,
          );
          const wide = all
            .filter((e) => !all.includes(e.parentElement!))
            .slice(0, 5)
            .map((e) => `${e.tagName.toLowerCase()}.${e.className}`);
          return `多出 ${extra}px：${wide.join("、")}`;
        });
        if (overflow)
          reports.push(
            `${route.source}（${info.project.name}、${vp.width}px）頁面有水平捲軸，${overflow}`,
          );
        for (const theme of ["light", "dark"] as const) {
          const ctx = { route: route.source, width: vp.width, theme };
          await current.emulateMedia({ colorScheme: theme });
          // 主題切換的顏色轉場要結束，axe 才量到最終的顏色
          await settleTransitions(current);
          const { page: nextPage, report } = await axeCheckWithFirefoxRecovery(
            current,
            info,
            ctx,
            (fresh) => load(fresh, theme),
          );
          current = nextPage;
          if (report) reports.push(report);
          if (shots && info.project.name === "chromium") {
            const dir = path.join(outDir, "screenshots", `${vp.width}`, theme);
            mkdirSync(dir, { recursive: true });
            await current.screenshot({
              path: path.join(dir, `${slug(route.source)}.jpg`),
              fullPage: true,
              type: "jpeg",
              quality: 70,
              animations: "disabled",
            });
          }
        }
        expect(reports, reports.join("\n\n")).toEqual([]);
      });
    }
  });
}

function waitPreview502(page: Page, styleName: string) {
  return page.waitForResponse((res) => {
    if (res.request().method() !== "POST") return false;
    if (!res.url().includes("/api/ass-styles/preview")) return false;
    if (res.status() !== 502) return false;
    try {
      const payload = res.request().postDataJSON() as { style?: string } | null;
      return payload?.style === styleName;
    } catch {
      return false;
    }
  });
}

async function checkPageAndDialogOverflow(page: Page, label: string, checkDialog: boolean) {
  return page.evaluate(
    ({ lbl, withDialog }) => {
      const issues: string[] = [];
      const pageExtra = document.documentElement.scrollWidth - window.innerWidth;
      if (pageExtra > 0) issues.push(`${lbl} 整頁水平溢位 ${pageExtra}px`);
      if (withDialog) {
        const dlg = document.querySelector<HTMLElement>(".dialog");
        if (!dlg) {
          issues.push(`${lbl} 找不到 .dialog`);
        } else {
          const dlgExtra = dlg.scrollWidth - dlg.clientWidth;
          if (dlgExtra > 0) issues.push(`${lbl} .dialog 水平溢位 ${dlgExtra}px`);
        }
      }
      return issues;
    },
    { lbl: label, withDialog: checkDialog },
  );
}

test.describe("ASS 樣式預覽降級與彈窗 a11y（Issue #51）", () => {
  for (const vp of WIDTHS) {
    test(`/styles 縮圖失敗態與預覽彈窗 ${vp.width}px 淺色與深色`, async ({ page }, info) => {
      const loadCompare502 = async (p: Page, theme: "light" | "dark") => {
        await p.setViewportSize(vp);
        await p.emulateMedia({ colorScheme: theme });
        // 在 goto 前註冊首次 style === "default" 502 等待，兼顧 1280px 立即觸發與 375px 捲入觸發
        const thumb502 = waitPreview502(p, "default");
        await p.goto("/styles");
        await waitReady(p, /字幕樣式/);

        const compareBtn = p.getByRole("button", { name: /放大預覽「default」樣式/ });
        await compareBtn.scrollIntoViewIfNeeded();
        await thumb502;
        await expect(compareBtn.getByText(/預覽尚未可用/)).toBeVisible();
      };

      const openModal502 = async (p: Page) => {
        // 點擊 "default" 列表列「預覽」前註冊新鮮 502 等待（精準綁定 Modal 自身請求）
        const builtinSection = p.locator("section", {
          has: p.getByRole("heading", { name: "內建樣式" }),
        });
        const defaultRow = builtinSection.locator("li", {
          has: p.getByRole("link", { name: "default", exact: true }),
        });
        const modal502 = waitPreview502(p, "default");
        await defaultRow.getByRole("button", { name: "預覽" }).click();
        await modal502;

        const dialog = p.getByRole("dialog");
        await expect(dialog.locator(".callout")).toBeVisible();
        await expect(dialog.locator(".style-preview__approx-bar")).toBeVisible();
      };

      let current = page;
      await loadCompare502(current, "light");

      const reports: string[] = [];
      reports.push(...(await checkPageAndDialogOverflow(current, `/styles ${vp.width}px`, false)));
      for (const theme of ["light", "dark"] as const) {
        await current.emulateMedia({ colorScheme: theme });
        await settleTransitions(current);
        const { page: nextPage, report } = await axeCheckWithFirefoxRecovery(
          current,
          info,
          { route: "/styles (compare-502)", width: vp.width, theme },
          (fresh) => loadCompare502(fresh, theme),
        );
        current = nextPage;
        if (report) reports.push(report);
      }

      await openModal502(current);

      reports.push(
        ...(await checkPageAndDialogOverflow(current, `/styles modal ${vp.width}px`, true)),
      );
      for (const theme of ["light", "dark"] as const) {
        await current.emulateMedia({ colorScheme: theme });
        await settleTransitions(current);
        const { page: nextPage, report } = await axeCheckWithFirefoxRecovery(
          current,
          info,
          { route: "/styles (preview-modal-502)", width: vp.width, theme },
          async (fresh) => {
            await loadCompare502(fresh, theme);
            await openModal502(fresh);
          },
        );
        current = nextPage;
        if (report) reports.push(report);
      }

      expect(reports, reports.join("\n\n")).toEqual([]);
    });

    test(`/styles/default 內嵌降級與放大彈窗 ${vp.width}px 淺色與深色`, async ({ page }, info) => {
      const loadInline502 = async (p: Page, theme: "light" | "dark") => {
        await p.setViewportSize(vp);
        await p.emulateMedia({ colorScheme: theme });
        // 導覽前註冊內嵌預覽 502 等待
        const inline502 = waitPreview502(p, "default");
        await p.goto("/styles/default");
        await waitReady(p, /^default$/);
        await inline502;

        await expect(p.locator(".style-preview__error .callout")).toBeVisible();
        await expect(p.locator(".style-preview__approx-bar")).toBeVisible();
      };

      const openExpandModal502 = async (p: Page) => {
        // 點擊「放大預覽」前註冊新鮮 502 等待
        const expand502 = waitPreview502(p, "default");
        await p.getByRole("button", { name: "放大預覽" }).click();
        await expand502;

        const dialog = p.getByRole("dialog");
        await expect(dialog.locator(".callout")).toBeVisible();
        await expect(dialog.locator(".style-preview__approx-bar")).toBeVisible();
      };

      let current = page;
      await loadInline502(current, "light");

      const reports: string[] = [];
      reports.push(
        ...(await checkPageAndDialogOverflow(current, `/styles/default ${vp.width}px`, false)),
      );
      for (const theme of ["light", "dark"] as const) {
        await current.emulateMedia({ colorScheme: theme });
        await settleTransitions(current);
        const { page: nextPage, report } = await axeCheckWithFirefoxRecovery(
          current,
          info,
          { route: "/styles/default (inline-502)", width: vp.width, theme },
          (fresh) => loadInline502(fresh, theme),
        );
        current = nextPage;
        if (report) reports.push(report);
      }

      await openExpandModal502(current);

      reports.push(
        ...(await checkPageAndDialogOverflow(current, `/styles/default modal ${vp.width}px`, true)),
      );
      for (const theme of ["light", "dark"] as const) {
        await current.emulateMedia({ colorScheme: theme });
        await settleTransitions(current);
        const { page: nextPage, report } = await axeCheckWithFirefoxRecovery(
          current,
          info,
          { route: "/styles/default (expand-modal-502)", width: vp.width, theme },
          async (fresh) => {
            await loadInline502(fresh, theme);
            await openExpandModal502(fresh);
          },
        );
        current = nextPage;
        if (report) reports.push(report);
      }

      expect(reports, reports.join("\n\n")).toEqual([]);
    });
  }
});
