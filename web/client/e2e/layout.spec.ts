// UI 稽核後續（docs/ui/README.md 10.33）中 jsdom 驗不到的排版：搜尋表單的按鈕對齊、時間刻度不重疊、
// 窄螢幕的篩選按鈕真的會收合、影音詳情的頻道名稱、導覽底部的登出靠左。
import type { Locator, Page } from "@playwright/test";

import { expect, test, waitReady } from "./support/test";

async function noHorizontalScroll(page: Page) {
  const extra = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth);
  expect(extra, `${page.url()} 有水平捲軸（多 ${extra}px）`).toBeLessThanOrEqual(0);
}

async function box(l: Locator) {
  const b = await l.boundingBox();
  expect(b, "沒有排版").not.toBeNull();
  return b!;
}

/** 搜尋表單：語言輸入框與「搜尋」按鈕的上緣與高度相同 */
async function searchAligned(page: Page) {
  await page.goto("/search");
  await waitReady(page, /搜尋/);
  const form = page.locator("form.search-form");
  const input = await box(form.getByLabel("語言（選填）"));
  const button = await box(form.getByRole("button", { name: "搜尋", exact: true }));
  expect(Math.abs(input.y - button.y), "上緣").toBeLessThanOrEqual(0.5);
  expect(Math.abs(input.height - button.height), "高度").toBeLessThanOrEqual(0.5);
}

test.describe("1280px", () => {
  test("搜尋表單的按鈕和輸入框對齊", async ({ page }) => {
    await searchAligned(page);
  });

  test("影音詳情的頻道顯示名稱並連到依頻道篩選的媒體庫", async ({ page, env }) => {
    await page.goto(`/items/${env.noteItem}`);
    await waitReady(page, /^Video \d+ about/);
    const link = page.locator(".item__meta").getByRole("link", { name: /^只看頻道 Channel \d+$/ });
    await expect(link).toBeVisible();
    expect(await link.getAttribute("href")).toMatch(/^\/library\?channel=/);
  });

  test("導覽底部的登出和偏好設定的標籤一樣靠左", async ({ page }) => {
    await page.goto("/");
    await waitReady(page, "總覽");
    // 文字本身的左緣（按鈕整列寬，量的是文字節點）
    const textLeft = (sel: string) =>
      page
        .locator(sel)
        .first()
        .evaluate((el) => {
          const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
          const node = walker.nextNode();
          const r = document.createRange();
          r.selectNodeContents(node!);
          return r.getBoundingClientRect().left;
        });
    const logout = await textLeft("nav.nav .nav__footer > .button");
    const label = await textLeft("nav.nav .prefs label");
    expect(Math.abs(logout - label)).toBeLessThanOrEqual(2);
  });
});

test.describe("375px", () => {
  test.use({ viewport: { width: 375, height: 667 } });

  test("搜尋表單的按鈕和輸入框對齊，沒有水平捲軸", async ({ page }) => {
    await searchAligned(page);
    await noHorizontalScroll(page);
  });

  test("影音詳情的時間刻度彼此至少相隔 8px，0 與結尾都在", async ({ page, env }) => {
    await page.goto(`/items/${env.noteItem}`);
    await waitReady(page, /^Video \d+ about/);
    const ticks = page.locator(".sband--full .sband__tick");
    await expect(ticks.first()).toBeVisible();
    // 量到寬度之後（ResizeObserver 的下一輪）才會換成新的刻度：重試到穩定
    await expect(async () => {
      const boxes = await ticks.evaluateAll((els) =>
        els.map((e) => {
          const r = e.getBoundingClientRect();
          return { text: e.textContent, left: r.left, right: r.right };
        }),
      );
      expect(boxes.length).toBeGreaterThanOrEqual(2);
      expect(boxes[0]!.text).toMatch(/^0+:00$/);
      for (let i = 1; i < boxes.length; i++)
        expect(
          boxes[i]!.left - boxes[i - 1]!.right,
          `${boxes[i - 1]!.text} 與 ${boxes[i]!.text}`,
        ).toBeGreaterThanOrEqual(7.5);
    }).toPass();
    await noHorizontalScroll(page);
  });

  test("媒體庫的篩選條件收成一個按鈕，展開後才看得到", async ({ page }) => {
    await page.goto("/library");
    await waitReady(page, "媒體庫");
    const toggle = page.getByRole("button", { name: /^篩選/ });
    await expect(toggle).toBeVisible();
    await expect(page.getByLabel("平台", { exact: true })).toBeHidden();
    await toggle.click();
    await expect(page.getByLabel("平台", { exact: true })).toBeVisible();
    await noHorizontalScroll(page);
  });
});

// docs/ui/README.md 10.35：.login 的 grid 欄寬原本取 min-content（密碼欄的固有寬度）、OIDC 按鈕不折行，
// 窄螢幕的卡片比視窗寬，被 overflow: hidden 切掉右側。
test.describe("320px", () => {
  test.use({ viewport: { width: 320, height: 640 } });

  test("登入頁：OIDC 的長主機名稱折行顯示完整，卡片在視窗內、左右留白相同", async ({ page }) => {
    const host = "login.microsoftonline.com";
    await page.route("**/api/auth/methods", (route) =>
      route.fulfill({ json: { oidc: { enabled: true, host }, insecure_no_auth: false } }),
    );
    await page.goto("/login");
    const oidc = page.getByRole("link", { name: `用 ${host} 登入` });
    await expect(oidc).toBeVisible();
    await page.evaluate(() => document.fonts.ready.then(() => undefined));
    const card = await box(page.locator(".login__card"));
    const right = 320 - (card.x + card.width);
    expect(card.x, "卡片左緣").toBeGreaterThanOrEqual(0);
    expect(right, "卡片右緣").toBeGreaterThanOrEqual(0);
    expect(Math.abs(card.x - right), "左右留白").toBeLessThanOrEqual(1);
    // 顯示密碼的切換鈕完整在卡片裡
    const toggle = await box(page.getByRole("button", { name: "顯示密碼" }));
    expect(toggle.x + toggle.width).toBeLessThanOrEqual(card.x + card.width);
    // 主機名稱不截斷：文字整段在按鈕裡
    const [text, link] = await oidc.evaluate((a) => {
      const r = document.createRange();
      r.selectNodeContents(a);
      return [r.getBoundingClientRect().toJSON(), a.getBoundingClientRect().toJSON()] as DOMRect[];
    });
    expect(text!.left).toBeGreaterThanOrEqual(link!.left);
    expect(text!.right).toBeLessThanOrEqual(link!.right);
    expect(link!.right).toBeLessThanOrEqual(card.x + card.width);
    await noHorizontalScroll(page);
  });
});
