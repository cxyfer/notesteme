// 登入頁的背景時間帶是裝飾：它的 chunk 讀取失敗時，登入頁照常顯示（不換成路由的錯誤畫面）。
// vi.mock 作用在整個檔案，所以跟 LoginPage.test.tsx 分開。
import { act, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { renderRoute } from "../test/render";

const backdrop = vi.hoisted(() => ({ loads: 0 }));
vi.mock("@shared/LoginBackdrop", () => {
  backdrop.loads++;
  throw new Error("Failed to fetch dynamically imported module");
});

const fetchMock = vi.fn<typeof fetch>();
beforeEach(() => {
  fetchMock.mockReset();
  fetchMock.mockImplementation(
    async () =>
      new Response("{}", { status: 200, headers: { "Content-Type": "application/json" } }),
  );
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => vi.unstubAllGlobals());

describe("登入頁：背景時間帶讀取失敗", () => {
  it("不顯示時間帶，登入表單照常可用", async () => {
    const { container } = renderRoute("/login");
    await screen.findByLabelText("密碼");
    await waitFor(() => expect(backdrop.loads).toBeGreaterThan(0));
    // 等 lazy 的失敗傳到 React
    await act(async () => {
      await new Promise((r) => setTimeout(r, 50));
    });
    expect(screen.queryByText(/Something went wrong/)).toBeNull();
    expect(screen.getByLabelText("密碼")).toBeTruthy();
    expect(screen.getByRole("button", { name: "登入" })).toBeTruthy();
    expect(container.querySelector(".login__backdrop")).toBeNull();
  });
});
