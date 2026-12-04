import { act, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import i18next from "i18next";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { FINE_POINTER } from "../shell/media";
import { expectNoA11yViolations } from "../test/axe";
import { renderRoute } from "../test/render";

const fetchMock = vi.fn<typeof fetch>();
const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json" } });

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal("fetch", fetchMock);
});
afterEach(() => vi.unstubAllGlobals());

// 後端的登入：回應中的 next 是請求的 next 通過檢查後的值（ENTRY-R6）；這裡只模擬「以 / 開頭、第二個字元不是 /」。
async function echoNext(_input: unknown, init?: RequestInit) {
  document.cookie = "notesteme_csrf=t; path=/";
  const body = JSON.parse(String(init?.body ?? "{}")) as { next?: string };
  const n = body.next ?? "/";
  const next = n.startsWith("/") && !n.startsWith("//") ? n : "/";
  return json(200, { expires_at: "2026-12-01T00:00:00Z", next });
}

// 登入頁也會讀 GET /api/auth/methods；取出登入的那一次請求。
function loginCall() {
  const call = fetchMock.mock.calls.find(([u]) => u === "/api/auth/login");
  if (!call) throw new Error("沒有送出 POST /api/auth/login");
  return call;
}

async function submit(password: string) {
  const input = await screen.findByLabelText("密碼");
  await userEvent.clear(input);
  await userEvent.type(input, password);
  await userEvent.click(screen.getByRole("button", { name: "登入" }));
}

// /add 之後的媒體庫與「新增」抽屜會讀的 API
function mockAddRoutes() {
  const login = fetchMock.getMockImplementation()!;
  fetchMock.mockImplementation(async (input, init) => {
    if (input === "/api/auth/login") return login(input, init);
    if (input === "/api/resolve") return json(422, { code: "unrecognized_url", message: "x" });
    if (String(input).startsWith("/api/profiles")) return json(200, { profiles: [] });
    return json(200, { items: [], total: 0 });
  });
}

describe("登入頁", () => {
  it("背景是共用的示意時間帶：aria-hidden、沒有可以聚焦的元素、不讀任何資料（axe 無違規）", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    const { container } = renderRoute("/login");
    await screen.findByLabelText("密碼");
    // 時間帶是 lazy 載入（web/shared/src/LoginBackdrop.tsx）
    const backdrop = await waitFor(() => {
      const el = container.querySelector(".login__backdrop");
      if (!el) throw new Error("時間帶還沒載入");
      return el;
    });
    expect(backdrop.getAttribute("aria-hidden")).toBe("true");
    expect(backdrop.querySelector("svg .login__playhead")).toBeTruthy();
    expect(backdrop.querySelectorAll("button, a, input, [tabindex]")).toHaveLength(0);
    // 玻璃卡片：字標是標題
    const card = container.querySelector("section.login__card");
    expect(card?.getAttribute("aria-labelledby")).toBe(
      screen.getByRole("heading", { level: 1 }).id,
    );
    // 只讀登入方式，時間帶不呼叫 API
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(fetchMock.mock.calls.map(([u]) => String(u))).toEqual(["/api/auth/methods"]);
    await expectNoA11yViolations(container);
  });

  it("閒置：沒有錯誤訊息，密碼欄沒有 aria-invalid，給密碼管理器的帳號欄是隱藏的", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    const { container } = renderRoute("/login");
    const input = await screen.findByLabelText("密碼");
    expect(input.getAttribute("type")).toBe("password");
    expect(input.getAttribute("autocomplete")).toBe("current-password");
    expect(input.getAttribute("aria-invalid")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
    // 訊息的位置事先保留，aria-describedby 一直指著它
    const describedBy = input.getAttribute("aria-describedby")!;
    expect(document.getElementById(describedBy)?.textContent).toBe("");
    const user = container.querySelector<HTMLInputElement>('input[autocomplete="username"]')!;
    expect(user.hidden).toBe(true);
    expect(user.value).toBe("notesteme");
    expect(screen.getByRole("button", { name: "登入" })).toHaveProperty("disabled", false);
  });

  it("密碼錯誤：欄位下方顯示「密碼不正確。」（role=alert），密碼欄 aria-invalid 並以 aria-describedby 連到訊息", async () => {
    fetchMock.mockImplementation(async (input) =>
      input === "/api/auth/methods"
        ? json(200, {})
        : json(401, { code: "invalid_password", message: "invalid password" }),
    );
    const { container } = renderRoute("/login");
    await submit("wrong");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe("密碼不正確。");
    // 不再用說明框（ErrorCallout）
    expect(container.querySelector(".callout")).toBeNull();
    const input = screen.getByLabelText("密碼");
    expect(input.getAttribute("aria-invalid")).toBe("true");
    expect(document.getElementById(input.getAttribute("aria-describedby")!)?.contains(alert)).toBe(
      true,
    );
    expect(container.querySelector(".login__well")?.hasAttribute("data-invalid")).toBe(true);
    // 錯誤後把焦點帶回密碼欄，方便立即重新輸入
    expect(document.activeElement).toBe(input);
    const [url, init] = loginCall();
    expect(url).toBe("/api/auth/login");
    expect(init!.body).toBe('{"password":"wrong"}');
    await expectNoA11yViolations(container);
  });

  it("鎖定：訊息只宣告一次（帶鎖定當下的秒數，之後不變），倒數顯示在停用的按鈕上，時間到後恢復", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      fetchMock.mockImplementation(async (input) =>
        input === "/api/auth/methods"
          ? json(200, {})
          : json(429, { code: "login_locked", message: "locked", retry_after_s: 3 }),
      );
      const { container } = renderRoute("/login");
      await submit("x");
      const alert = await screen.findByRole("alert");
      // 停用的按鈕不在 Tab 順序裡：要等多久要從 alert（與密碼欄的 aria-describedby）就聽得到
      expect(alert.textContent).toBe("連續失敗太多次，登入暫停 3 秒。");
      const input = screen.getByLabelText("密碼");
      expect(document.getElementById(input.getAttribute("aria-describedby")!)?.textContent).toBe(
        "連續失敗太多次，登入暫停 3 秒。",
      );
      // 鎖定不是密碼欄的錯
      expect(screen.getByLabelText("密碼").getAttribute("aria-invalid")).toBeNull();
      expect(screen.getByRole("button", { name: "3 秒後可再試" })).toHaveProperty("disabled", true);
      await vi.advanceTimersByTimeAsync(1000);
      await screen.findByRole("button", { name: "2 秒後可再試" });
      // 同一個 alert 節點、同樣的文字：倒數不會每秒朗讀
      expect(screen.getByRole("alert")).toBe(alert);
      expect(alert.textContent).toBe("連續失敗太多次，登入暫停 3 秒。");
      await expectNoA11yViolations(container);
      await vi.advanceTimersByTimeAsync(2100);
      await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
      expect(screen.getByRole("button", { name: "登入" })).toHaveProperty("disabled", false);
    } finally {
      vi.useRealTimers();
    }
  });

  it("鎖定（en）：1 秒用單數「1 second」", async () => {
    await act(async () => {
      await i18next.changeLanguage("en");
    });
    fetchMock.mockImplementation(async (input) =>
      input === "/api/auth/methods"
        ? json(200, {})
        : json(429, { code: "login_locked", message: "locked", retry_after_s: 1 }),
    );
    renderRoute("/login");
    const input = await screen.findByLabelText("Password");
    await userEvent.type(input, "x");
    await userEvent.click(screen.getByRole("button", { name: "Sign in" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toBe("Too many failed attempts. Sign-in is paused for 1 second.");
    expect(i18next.t("login.lockedNotice", { count: 60 })).toBe(
      "Too many failed attempts. Sign-in is paused for 60 seconds.",
    );
  });

  it("其他錯誤（例如 500）也顯示在欄位下方，用一般的錯誤說明", async () => {
    fetchMock.mockImplementation(async (input) =>
      input === "/api/auth/methods"
        ? json(200, {})
        : json(500, { code: "internal", message: "伺服器發生錯誤" }),
    );
    renderRoute("/login");
    await submit("pw");
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).not.toBe("");
    expect(screen.getByLabelText("密碼").getAttribute("aria-invalid")).toBeNull();
  });

  it("顯示密碼：名稱固定、以 aria-pressed 表示狀態，切換密碼欄的 type", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    renderRoute("/login");
    const input = await screen.findByLabelText("密碼");
    const toggle = screen.getByRole("button", { name: "顯示密碼" });
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    await userEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    expect(input.getAttribute("type")).toBe("text");
    expect(screen.getByRole("button", { name: "顯示密碼" })).toBe(toggle);
    await userEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    expect(input.getAttribute("type")).toBe("password");
  });

  it("登入後導回原本的路徑", async () => {
    fetchMock.mockImplementation(echoNext);
    const { router } = renderRoute("/login?redirect=%2Fqueue");
    await submit("pw");
    await screen.findByRole("heading", { level: 1, name: "佇列" });
    expect(router.state.location.pathname).toBe("/queue");
  });

  it("導回帶 query 的路徑", async () => {
    fetchMock.mockImplementation(echoNext);
    const { router } = renderRoute("/login?redirect=%2Fqueue%3Fx%3D1");
    await submit("pw");
    await screen.findByRole("heading", { level: 1, name: "佇列" });
    expect(router.state.location.pathname).toBe("/queue");
    expect(router.state.location.searchStr).toBe("?x=1");
  });

  it("不安全的 redirect（//evil.example）不送出，回到首頁（UI-7 起是總覽）", async () => {
    fetchMock.mockImplementation(echoNext);
    const { router } = renderRoute("/login?redirect=%2F%2Fevil.example");
    await submit("pw");
    await screen.findByRole("heading", { level: 1, name: "總覽" });
    expect(router.state.location.pathname).toBe("/");
  });

  it("登入後前往回應中的 next（分享帶來的網址，ENTRY-R5、R6）", async () => {
    fetchMock.mockImplementation(echoNext);
    mockAddRoutes();
    const { router } = renderRoute(
      "/login?next=%2Fadd%3Furl%3Dhttps%253A%252F%252Fyoutu.be%252Fabc123xxxxx",
    );
    await submit("pw");
    const [, init] = loginCall();
    expect(JSON.parse(String(init!.body))).toEqual({
      password: "pw",
      next: "/add?url=https%3A%2F%2Fyoutu.be%2Fabc123xxxxx",
    });
    // /add 打開「新增」抽屜並帶入網址，再換成媒體庫
    expect(await screen.findByDisplayValue("https://youtu.be/abc123xxxxx")).toBeTruthy();
    expect(router.state.location.pathname).toBe("/library");
  });

  it("不使用登入頁網址中的 next，只用回應中的 next", async () => {
    fetchMock.mockImplementation(async () => {
      document.cookie = "notesteme_csrf=t; path=/";
      return json(200, { expires_at: "2026-12-01T00:00:00Z", next: "/" });
    });
    const { router } = renderRoute("/login?next=%2Fqueue");
    await submit("pw");
    await screen.findByRole("heading", { level: 1, name: "總覽" });
    expect(router.state.location.pathname).toBe("/");
  });

  it("登出後回到登入頁", async () => {
    document.cookie = "notesteme_csrf=t; path=/";
    fetchMock.mockImplementation(async (input) => {
      if (input !== "/api/auth/logout") {
        return new Response(JSON.stringify({ items: [], total: 0 }), { status: 200 });
      }
      document.cookie = "notesteme_csrf=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/";
      return new Response(null, { status: 204 });
    });
    const { router } = renderRoute("/library");
    await userEvent.click(await screen.findByRole("button", { name: "登出" }));
    await screen.findByLabelText("密碼");
    expect(router.state.location.pathname).toBe("/login");
    // 媒體庫一打開就會讀列表：找出登出的那一次呼叫
    const call = fetchMock.mock.calls.find(([u]) => u === "/api/auth/logout");
    expect(call).toBeDefined();
    const [, init] = call!;
    expect((init!.headers as Record<string, string>)["X-CSRF-Token"]).toBe("t");
  });

  it("OIDC 啟用時顯示「用 <主機名稱> 登入」，連到 start 並帶上要回去的頁面", async () => {
    fetchMock.mockImplementation(async (input) =>
      input === "/api/auth/methods"
        ? json(200, { oidc: { enabled: true, host: "id.example.com" } })
        : json(401, { code: "invalid_password", message: "x" }),
    );
    renderRoute("/login?next=%2Fitems%2Fabc%3Ft%3D12");
    const link = await screen.findByRole("link", { name: "用 id.example.com 登入" });
    expect(link.getAttribute("href")).toBe("/api/auth/oidc/start?next=%2Fitems%2Fabc%3Ft%3D12");
    // 玻璃的外框膠囊按鈕，前面有「或」
    expect(link.className).toContain("button--outline");
    expect(screen.getByText("或")).toBeTruthy();
    await expectNoA11yViolations();
  });

  it("沒有啟用 OIDC 或讀取失敗時不顯示 OIDC 按鈕", async () => {
    fetchMock.mockImplementation(async (input) =>
      input === "/api/auth/methods" ? json(200, { oidc: { enabled: false } }) : json(500, {}),
    );
    renderRoute("/login");
    await screen.findByLabelText("密碼");
    await waitFor(() => expect(fetchMock).toHaveBeenCalled());
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("背景動態可以暫停與恢復（名稱固定、以 aria-pressed 表示狀態）", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    const { container } = renderRoute("/login");
    await screen.findByLabelText("密碼");
    const toggle = screen.getByRole("button", { name: "暫停背景動態" });
    const main = container.querySelector("main.login")!;
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    expect(main.getAttribute("data-motion")).toBeNull();
    await userEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("true");
    expect(main.getAttribute("data-motion")).toBe("paused");
    await userEvent.click(toggle);
    expect(toggle.getAttribute("aria-pressed")).toBe("false");
    expect(main.getAttribute("data-motion")).toBeNull();
    await expectNoA11yViolations(container);
  });
});

describe("登入頁：自動聚焦密碼欄", () => {
  function pointer(fine: boolean) {
    vi.stubGlobal(
      "matchMedia",
      (q: string) =>
        ({
          matches: fine && q === FINE_POINTER,
          media: q,
          addEventListener() {},
          removeEventListener() {},
        }) as unknown as MediaQueryList,
    );
  }

  it("觸控裝置（沒有精確指標）不自動聚焦密碼欄，避免彈出螢幕鍵盤", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    pointer(false);
    renderRoute("/login");
    const input = await screen.findByLabelText("密碼");
    expect(document.activeElement).not.toBe(input);
  });

  it("有滑鼠或觸控板時自動聚焦密碼欄", async () => {
    fetchMock.mockImplementation(async () => json(200, {}));
    pointer(true);
    renderRoute("/login");
    const input = await screen.findByLabelText("密碼");
    expect(document.activeElement).toBe(input);
  });
});
