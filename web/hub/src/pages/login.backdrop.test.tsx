// 登入頁的背景時間帶是裝飾：它的 chunk 讀取失敗時，登入頁照常顯示（不換成路由的錯誤畫面）。
// vi.mock 作用在整個檔案，所以跟 login.test.tsx 分開。
import { act, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import * as f from "../test/fixtures";
import { mockApi } from "../test/mockApi";
import { renderRoute } from "../test/render";

const backdrop = vi.hoisted(() => ({ loads: 0 }));
vi.mock("@shared/LoginBackdrop", () => {
  backdrop.loads++;
  throw new Error("Failed to fetch dynamically imported module");
});

describe("登入頁：背景時間帶讀取失敗", () => {
  it("不顯示時間帶，登入方式照常顯示", async () => {
    mockApi({
      "GET /api/v1/me": f.meHandler(null),
      "GET /api/v1/auth/providers": () => f.providers,
    });
    renderRoute("/login");
    await screen.findAllByRole("link", { name: /^用 .+ 登入$/ });
    await waitFor(() => expect(backdrop.loads).toBeGreaterThan(0));
    // 等 lazy 的失敗傳到 React
    await act(async () => {
      await new Promise((r) => setTimeout(r, 50));
    });
    expect(screen.queryByText(/Something went wrong/)).toBeNull();
    expect(screen.getByRole("heading", { level: 1, name: "登入 Hub" })).toBeTruthy();
    expect(screen.getAllByRole("link", { name: /^用 .+ 登入$/ }).length).toBeGreaterThan(0);
    expect(document.querySelector(".login__backdrop")).toBeNull();
  });
});
