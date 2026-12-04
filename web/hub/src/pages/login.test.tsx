// Hub 登入頁的玻璃外觀（pages.md §14）：內容與行為不變，放在共用背景時間帶上的玻璃卡片裡。
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { expectNoA11yViolations } from "../test/axe";
import * as f from "../test/fixtures";
import { apiError, mockApi } from "../test/mockApi";
import { renderRoute } from "../test/render";

function card() {
  const el = document.querySelector<HTMLElement>("section.login__card");
  if (!el) throw new Error("沒有玻璃卡片");
  return el;
}

describe("登入頁：玻璃卡片與背景時間帶", () => {
  it("背景時間帶 aria-hidden、不能聚焦、不呼叫 API；登入方式在玻璃卡片裡（axe 無違規）", async () => {
    const api = mockApi({
      "GET /api/v1/me": f.meHandler(null),
      "GET /api/v1/auth/providers": () => f.providers,
    });
    renderRoute("/login");
    await screen.findAllByRole("link", { name: /^用 .+ 登入$/ });
    const backdrop = await waitFor(() => {
      const el = document.querySelector(".login__backdrop");
      if (!el) throw new Error("時間帶還沒載入");
      return el;
    });
    expect(backdrop.getAttribute("aria-hidden")).toBe("true");
    expect(backdrop.querySelectorAll("a, button, input, [tabindex]")).toHaveLength(0);
    // 只讀 me 與登入方式，時間帶不呼叫 API
    const paths = api.fetchMock.mock.calls.map(([u]) => new URL(String(u), "http://x").pathname);
    expect(new Set(paths)).toEqual(new Set(["/api/v1/me", "/api/v1/auth/providers"]));
    const c = card();
    expect(c.getAttribute("aria-labelledby")).toBe("login-title");
    expect(within(c).getByRole("heading", { level: 1, name: "登入 Hub" })).toBeTruthy();
    for (const a of within(c).getAllByRole("link", { name: /^用 .+ 登入$/ }))
      expect(a.className).toContain("button--outline");
    // 不依 email 合併的說明、下架申請的連結也在卡片裡
    expect(within(c).getByText(/第一次登入會建立另一個帳號/)).toBeTruthy();
    expect(within(c).getByRole("link", { name: "不需要登入：提出下架申請" })).toBeTruthy();
    await expectNoA11yViolations();
  });

  it("已登入時顯示「你已經以 … 登入」", async () => {
    mockApi({
      "GET /api/v1/me": f.meHandler(f.member),
      "GET /api/v1/auth/providers": () => f.providers,
    });
    renderRoute("/login");
    await waitFor(() => expect(within(card()).getByText(/你已經以 .+ 登入。/)).toBeTruthy());
  });

  it("讀取中顯示 spinner，失敗時顯示錯誤，沒有登入方式時顯示空狀態，都在卡片裡", async () => {
    let release: () => void = () => {};
    mockApi({
      "GET /api/v1/me": f.meHandler(null),
      "GET /api/v1/auth/providers": () =>
        new Promise((r) => {
          release = () => r({ providers: [] });
        }),
    });
    renderRoute("/login");
    await waitFor(() => expect(within(card()).getByRole("status")).toBeTruthy());
    release();
    await waitFor(() => expect(within(card()).getByText(/還沒有啟用任何登入方式/)).toBeTruthy());
  });

  it("讀取登入方式失敗時顯示錯誤（axe 無違規）", async () => {
    mockApi({
      "GET /api/v1/me": f.meHandler(null),
      "GET /api/v1/auth/providers": () => apiError(500, "internal", "boom"),
    });
    renderRoute("/login");
    await waitFor(() => expect(within(card()).getByRole("alert")).toBeTruthy(), { timeout: 5000 });
    await expectNoA11yViolations();
  });

  it("滿版背景動態可以暫停與恢復（aria-pressed 與 data-motion 同步）", async () => {
    mockApi({
      "GET /api/v1/me": f.meHandler(null),
      "GET /api/v1/auth/providers": () => f.providers,
    });
    renderRoute("/login");
    await screen.findAllByRole("link", { name: /^用 .+ 登入$/ });
    const toggle = screen.getByRole("button", { name: "暫停背景動態" });
    const root = document.querySelector<HTMLElement>(".login")!;
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    expect(root.getAttribute("data-motion")).toBeNull();
    await userEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    expect(root.getAttribute("data-motion")).toBe("paused");
    await expectNoA11yViolations();
  });
});
