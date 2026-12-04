import { readFileSync } from "node:fs";

import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";

import { queryKeys } from "../../api/queryKeys";
import { expectNoA11yViolations } from "../../test/axe";
import { notifier } from "../../test/m4Fixtures";
import { apiError, mockApi, type MockHandler } from "../../test/mockApi";
import { renderRoute, signIn } from "../../test/render";
import { SETTINGS_SECTIONS } from "../SettingsPage";

const SECRET_KEY = "sk-test-SECRET-abcd1234";
const TOKEN = "nst_PLAINTEXT_TOKEN_value";

const SYSTEM = {
  version: "1.4.0",
  schema_version: 42,
  listen: "127.0.0.1:8080",
  listen_source: "default",
  data: "/data",
  data_source: "env",
  tools: {
    "yt-dlp": {
      path: "/data/tools/yt-dlp",
      source: "managed",
      available: true,
      version: "2026.11.01",
    },
    ffmpeg: { path: "", source: "path", available: false, error: "找不到 ffmpeg" },
  },
  yt_dlp: { pinned: null, previous: "2026.10.01" },
  alerts: [],
  backup: { last_ok_at: null, last_error: null, next_run_at: null },
};

const SESSIONS = {
  sessions: [
    {
      id: "s1",
      method: "oidc",
      created_at: "2026-11-20T00:00:00Z",
      last_seen_at: "2026-11-23T00:00:00Z",
      ip: "192.0.2.1",
      user_agent: "Firefox",
      current: true,
    },
    {
      id: "s2",
      method: "password",
      created_at: "2026-11-19T00:00:00Z",
      last_seen_at: "2026-11-22T00:00:00Z",
      ip: "192.0.2.2",
      user_agent: "Safari",
      current: false,
    },
  ],
};

const TOKENS = {
  tokens: [
    {
      id: "t1",
      name: "claude-code",
      prefix: "nst_ab",
      scopes: ["agent", "read"],
      created_at: "2026-11-01T00:00:00Z",
    },
    {
      id: "t2",
      name: "old",
      prefix: "nst_cd",
      scopes: ["read"],
      created_at: "2026-10-01T00:00:00Z",
      revoked_at: "2026-10-02T00:00:00Z",
    },
  ],
};

const COOKIES = {
  cookies: [
    {
      platform: "youtube",
      state: "ok",
      updated_at: "2026-11-20T00:00:00Z",
      last_used_at: "2026-11-23T00:00:00Z",
      last_ok_at: "2026-11-23T00:00:00Z",
    },
    {
      platform: "bilibili",
      state: "expired",
      updated_at: "2026-11-01T00:00:00Z",
      last_used_at: "2026-11-22T00:00:00Z",
      last_ok_at: "2026-11-10T00:00:00Z",
      expired_at: "2026-11-22T00:00:00Z",
    },
  ],
};

const LANGUAGE = {
  targets: ["zh-Hant-TW"],
  caption_priority: [
    { lang: "original", kind: "manual" },
    { lang: "original", kind: "auto" },
  ],
  allow_platform_translated: false,
  fallback: ["supadata", "groq"],
  variant_strategy: "convert",
};

const PROVIDERS = [
  {
    id: "anthropic",
    type: "anthropic",
    kind: "llm",
    editable: false,
    defined_in: "builtin",
    testable: true,
    enabled_models: [],
    model_scoping: false,
    scope_version: 0,
    deprecations: [
      // 測試用的假公告：只驗證機制，不是真實的停用日期
      { model: "fake-model-1", after: "2099-01-31", replacement: "fake-model-2" },
    ],
  },
  {
    id: "voxtral",
    type: "mistral",
    kind: "asr",
    editable: false,
    defined_in: "config_file",
    testable: false,
    untestable_reason: "這種 provider 還沒有接上處理流程，無法測試連線。",
    enabled_models: [],
    model_scoping: false,
    scope_version: 0,
    deprecations: [],
  },
  {
    id: "whisperx",
    type: "command",
    kind: "asr",
    editable: false,
    defined_in: "config_file",
    testable: true,
    enabled_models: [],
    model_scoping: false,
    scope_version: 0,
    deprecations: [],
  },
] as const;

function settingsApi(routes: Record<string, MockHandler> = {}) {
  return mockApi({
    "GET /api/settings/services": () => ({ providers: { groq: { api_key_last4: "9z9z" } } }),
    "GET /api/settings/supadata": () => ({ mode: "auto" }),
    "GET /api/providers": () => ({ providers: PROVIDERS }),
    "GET /api/settings/providers": () => ({ providers: PROVIDERS }),
    "GET /api/settings/language": () => LANGUAGE,
    "GET /api/settings/agent": () => ({}),
    "GET /api/tokens": () => TOKENS,
    "GET /api/auth/sessions": () => SESSIONS,
    "GET /api/cookies": () => COOKIES,
    "GET /api/system": () => SYSTEM,
    "GET /api/glossaries/{scope}/{id}": (req) => ({
      scope: req.params.scope,
      id: req.params.id,
      terms: ["Notesteme"],
      updated_at: null,
    }),
    "GET /api/channels/{id}/term-candidates": () => ({
      candidates: [
        {
          id: "c1",
          term: "码农高天",
          state: "pending",
          item_id: "i1",
          created_at: "2026-11-20T00:00:00Z",
        },
        {
          id: "c2",
          term: "CPython",
          state: "accepted",
          item_id: "",
          created_at: "2026-11-19T00:00:00Z",
        },
      ],
    }),
    // UI-4：通知與預算（行為測試在 notifications.test.tsx）
    "GET /api/notifiers": () => ({ notifiers: [notifier("ops")] }),
    "GET /api/notifications": () => ({ notifications: [] }),
    "GET /api/settings/budget": () => ({ monthly_usd: 20, warn_at_percent: 80, timezone: "UTC" }),
    ...routes,
  });
}

async function openSection(section: string) {
  signIn();
  const utils = renderRoute(`/settings/${section}`);
  await screen.findByRole("heading", { level: 1, name: "設定" });
  return utils;
}

describe("設定頁的版面", () => {
  it("左側分區清單標出目前的分區，窄螢幕的下拉選單也能切換", async () => {
    settingsApi();
    const { router } = await openSection("language");
    const nav = screen.getByRole("navigation", { name: "設定分區" });
    expect(within(nav).getByRole("link", { name: "語言" }).getAttribute("aria-current")).toBe(
      "page",
    );
    expect(within(nav).getAllByRole("link")).toHaveLength(SETTINGS_SECTIONS.length);
    await userEvent.selectOptions(screen.getByRole("combobox", { name: "設定分區" }), "system");
    await waitFor(() => expect(router.state.location.pathname).toBe("/settings/system"));
    expect(await screen.findByText("外部工具")).toBeTruthy();
  });
});

describe("每個分區沒有 serious／critical 的 axe 問題", () => {
  for (const s of SETTINGS_SECTIONS) {
    it(s, async () => {
      settingsApi();
      const { container } = await openSection(s);
      // 等資料載入（有載入中的分區）
      await waitFor(() => expect(container.querySelector(".spinner")).toBeNull());
      await expectNoA11yViolations(container);
    });
  }
});

describe("服務與金鑰", () => {
  it("只顯示末四碼；更換時只送那一個 provider，送出後輸入框清空、key 不留在畫面上", async () => {
    let body: unknown;
    const api = settingsApi({
      "PUT /api/settings/{section}": (req) => {
        body = req.body;
        return {
          providers: { groq: { api_key_last4: "9z9z" }, openai: { api_key_last4: "1234" } },
        };
      },
    });
    await openSection("services");
    expect(await screen.findByText("已設定（末四碼 9z9z）")).toBeTruthy();
    expect(screen.getAllByText("尚未設定").length).toBeGreaterThan(0);

    const rows = screen.getAllByRole("listitem");
    const openai = rows.find((r) => within(r).queryByText("OpenAI"))!;
    await userEvent.click(within(openai).getByRole("button", { name: "設定 API key" }));
    const input = within(openai).getByLabelText("OpenAI 的 API key") as HTMLInputElement;
    expect(input.type).toBe("password");
    expect(input.autocomplete).toBe("new-password");
    await userEvent.type(input, SECRET_KEY);
    // 送出前輸入當下也絕不將明文 key 寫入 DOM value/defaultValue 屬性
    expect(input.getAttribute("value")).toBeNull();
    expect(input.outerHTML).not.toContain(SECRET_KEY);
    expect(document.body.innerHTML).not.toContain(SECRET_KEY);
    await userEvent.click(within(openai).getByRole("button", { name: "儲存 API key" }));

    await screen.findByText("已設定（末四碼 1234）");
    expect(body).toEqual({ providers: { openai: { api_key: SECRET_KEY } } });
    expect(api.calls("PUT", "/api/settings/services")).toHaveLength(1);
    expect(document.body.innerHTML).not.toContain(SECRET_KEY);
    expect(localStorage.length).toBe(0);
  });

  it("清除 key 要先確認", async () => {
    let body: unknown;
    settingsApi({
      "PUT /api/settings/{section}": (req) => {
        body = req.body;
        return { providers: {} };
      },
    });
    await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "清除 API key" }));
    const dialog = await screen.findByRole("dialog", { name: "清除 Groq 的 API key？" });
    expect(body).toBeUndefined();
    await userEvent.click(within(dialog).getByRole("button", { name: "清除 API key" }));
    await waitFor(() => expect(body).toEqual({ providers: { groq: { api_key: "" } } }));
  });

  it("provider 目錄：列出各來源、command 與 supadata 唯讀、停用公告（axe 無違規）", async () => {
    settingsApi({
      "GET /api/settings/providers": () => ({
        providers: [
          ...PROVIDERS,
          {
            id: "supadata",
            type: "supadata",
            kind: "transcript",
            editable: false,
            defined_in: "builtin",
            testable: true,
            enabled_models: [],
            model_scoping: false,
            scope_version: 0,
            deprecations: [],
          },
        ],
      }),
    });
    await openSection("services");
    const panel = (await screen.findByRole("heading", { name: "Provider 與測試連線" })).closest(
      ".settings-panel",
    ) as HTMLElement;
    const rows = await within(panel).findAllByRole("listitem");
    expect(rows.map((r) => within(r).getAllByText(/./)[0]!.textContent)).toEqual([
      "anthropic",
      "voxtral",
      "whisperx",
      "supadata",
    ]);
    // design-language.md §8：中繼資料是有名稱的欄位，不用「A · B · C」串接
    expect(within(rows[0]!).getByText("種類：LLM；類型：anthropic；來源：內建")).toBeTruthy();
    for (const r of rows) expect(r.textContent).not.toContain("·");
    expect(
      within(rows[0]!).getByText(
        /停用公告：模型 fake-model-1 在 2099-01-31 停止服務。 建議改用 fake-model-2。/,
      ),
    ).toBeTruthy();
    expect(
      within(rows[2]!).getByText("command 類型：只能在設定檔中定義，這裡唯讀顯示。"),
    ).toBeTruthy();
    // 不提供測試的 provider：按鈕停用並說明
    expect(
      (within(rows[1]!).getByRole("button", { name: "測試連線：voxtral" }) as HTMLButtonElement)
        .disabled,
    ).toBe(true);
    expect(
      within(rows[1]!).getByText("這種 provider 還沒有接上處理流程，無法測試連線。"),
    ).toBeTruthy();
    // command 與 supadata 皆維持唯讀：不可編輯、不可刪除、不可設定模型
    expect(within(rows[2]!).queryByRole("button", { name: /設定模型|編輯|刪除/ })).toBeNull();
    expect(within(rows[3]!).queryByRole("button", { name: /設定模型|編輯|刪除/ })).toBeNull();
    // builtin non-command 提供設定模型但不提供編輯／刪除
    expect(within(rows[0]!).getByRole("button", { name: "設定模型：anthropic" })).toBeTruthy();
    expect(within(rows[0]!).queryByRole("button", { name: /編輯|刪除/ })).toBeNull();
    await expectNoA11yViolations();
  });

  it("新增 DB provider：探索模型、改參數自動 abort、手動補增、零明文 key 洩漏", async () => {
    const signals: AbortSignal[] = [];
    let discoverCount = 0;
    let createdBody: unknown;
    const api = settingsApi({
      "POST /api/providers/discover-models": (req) => {
        discoverCount += 1;
        if (req.init.signal) signals.push(req.init.signal);
        if (discoverCount === 1) {
          return new Promise(() => {
            // 第一筆刻意 pending，驗證改 base_url 時自動 abort
          });
        }
        return {
          kind: "llm",
          provider_type: "openai",
          models: [
            { id: "deepseek-chat", display_name: "DeepSeek Chat" },
            { id: "deepseek-reasoner" },
          ],
          latency_ms: 42,
        };
      },
      "POST /api/providers": (req) => {
        createdBody = req.body;
        return {
          id: "deepseek",
          kind: "llm",
          type: "openai",
          defined_in: "database",
          editable: true,
          testable: true,
          base_url: "https://api.deepseek.com/v1",
          has_api_key: true,
          api_key_last4: "1234",
          enabled_models: [
            { id: "deepseek-chat", display_name: "DeepSeek Chat" },
            { id: "my-extra" },
          ],
          model_scoping: true,
          version: 1,
          scope_version: 1,
          deprecations: [],
        };
      },
    });
    const { queryClient } = await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "新增 API Provider" }));
    const drawer = await screen.findByRole("dialog", { name: "新增 API Provider" });
    await userEvent.type(within(drawer).getByLabelText("Provider ID"), "deepseek");
    await userEvent.type(within(drawer).getByLabelText("Base URL"), "https://old.example.com/v1");
    const drawerKeyInput = within(drawer).getByLabelText("API key") as HTMLInputElement;
    await userEvent.type(drawerKeyInput, SECRET_KEY);
    // 送出前輸入當下也絕不將明文 key 寫入 DOM value/defaultValue 屬性
    expect(drawerKeyInput.getAttribute("value")).toBeNull();
    expect(drawerKeyInput.outerHTML).not.toContain(SECRET_KEY);
    expect(document.body.innerHTML).not.toContain(SECRET_KEY);

    // 第一次探索 pending → 改 Base URL 應中止第一筆
    await userEvent.click(within(drawer).getByRole("button", { name: "抓取可用模型" }));
    await waitFor(() => expect(signals).toHaveLength(1));
    expect(signals[0]!.aborted).toBe(false);
    const urlInput = within(drawer).getByLabelText("Base URL");
    await userEvent.clear(urlInput);
    await userEvent.type(urlInput, "https://api.deepseek.com/v1");
    expect(signals[0]!.aborted).toBe(true);

    // 第二次探索成功並勾選 + 手動補增
    await userEvent.click(within(drawer).getByRole("button", { name: "抓取可用模型" }));
    expect(await within(drawer).findByText("找到 2 個可用模型（42 ms）")).toBeTruthy();
    await userEvent.click(within(drawer).getByLabelText(/DeepSeek Chat/));
    await userEvent.type(within(drawer).getByLabelText("手動新增模型 ID"), "my-extra");
    await userEvent.click(within(drawer).getByRole("button", { name: "新增" }));

    await userEvent.click(within(drawer).getByRole("button", { name: "儲存變更" }));
    await waitFor(() => expect(api.calls("POST", "/api/providers")).toHaveLength(1));
    expect(createdBody).toMatchObject({
      id: "deepseek",
      kind: "llm",
      type: "openai",
      base_url: "https://api.deepseek.com/v1",
      api_key: SECRET_KEY,
      enabled_models: [{ id: "deepseek-chat", display_name: "DeepSeek Chat" }, { id: "my-extra" }],
    });
    // 明文 key 不存在於 DOM、QueryCache、MutationCache、URL、localStorage
    expect(document.body.innerHTML).not.toContain(SECRET_KEY);
    expect(
      JSON.stringify(
        queryClient
          .getQueryCache()
          .getAll()
          .map((q) => q.state.data),
      ),
    ).not.toContain(SECRET_KEY);
    expect(
      JSON.stringify(
        queryClient
          .getMutationCache()
          .getAll()
          .map((m) => m.state.variables),
      ),
    ).not.toContain(SECRET_KEY);
    expect(window.location.href).not.toContain(SECRET_KEY);
    expect(localStorage.length).toBe(0);
  });

  it("編輯 DB provider 409 conflict 保留未存編輯、builtin scope 儲存 resetQueries、刪除 409 in_use 顯示 used_by", async () => {
    const dbProvider = {
      id: "openrouter",
      kind: "llm",
      type: "openai",
      defined_in: "database",
      editable: true,
      testable: true,
      base_url: "https://openrouter.ai/api/v1",
      has_api_key: true,
      api_key_last4: "9876",
      enabled_models: [{ id: "m1" }],
      model_scoping: true,
      version: 2,
      scope_version: 3,
      deprecations: [],
    };
    let putModelsBody: unknown;
    let adminGetCount = 0;
    const api = settingsApi({
      "GET /api/settings/providers": () => {
        adminGetCount += 1;
        const currentDb =
          adminGetCount >= 2
            ? { ...dbProvider, base_url: "https://server-latest.example.com/v1", version: 5 }
            : dbProvider;
        return { providers: [...PROVIDERS, currentDb] };
      },
      "PATCH /api/providers/{id}": () =>
        apiError(409, "conflict", "此設定已在其他地方被修改，請重新載入後再試。"),
      "PUT /api/providers/{id}/models": (req) => {
        putModelsBody = req.body;
        return {
          ...PROVIDERS[0],
          enabled_models: [{ id: "claude-sonnet-4" }],
          model_scoping: true,
          scope_version: 1,
        };
      },
      "DELETE /api/providers/{id}": () =>
        apiError(409, "in_use", "這個 provider 正被其他設定或進行中的工作使用，無法刪除。", {
          used_by: ["profile:standard"],
        }),
    });
    const { queryClient } = await openSection("services");
    // 預先塞入模型快取，驗證儲存 scope 後呼叫 resetQueries 清除
    queryClient.setQueryData(queryKeys.providerModels("anthropic", "llm"), {
      models: [{ id: "old" }],
    });

    // 1) 編輯 DB provider 遇 409 conflict 應保留使用者未存修改
    await userEvent.click(await screen.findByRole("button", { name: "編輯：openrouter" }));
    const editDrawer = await screen.findByRole("dialog", { name: "編輯 openrouter" });
    const urlInput = within(editDrawer).getByLabelText("Base URL") as HTMLInputElement;
    await userEvent.clear(urlInput);
    await userEvent.type(urlInput, "https://changed.example.com/v1");
    await userEvent.click(within(editDrawer).getByRole("button", { name: "儲存變更" }));
    const reloadBtn = await within(editDrawer).findByRole("button", { name: "重新載入最新設定" });
    expect(urlInput.value).toBe("https://changed.example.com/v1");
    // 點擊「重新載入最新設定」必須強制略過 staleTime 重新抓取最新設定
    await userEvent.click(reloadBtn);
    await waitFor(() => expect(urlInput.value).toBe("https://server-latest.example.com/v1"));
    expect(adminGetCount).toBeGreaterThanOrEqual(2);
    await userEvent.click(within(editDrawer).getByRole("button", { name: "關閉" }));

    // 2) builtin 設定模型範圍 + resetQueries
    await userEvent.click(screen.getByRole("button", { name: "設定模型：anthropic" }));
    const scopeDrawer = await screen.findByRole("dialog", { name: "設定 anthropic 的啟用模型" });
    await userEvent.type(within(scopeDrawer).getByLabelText("手動新增模型 ID"), "claude-sonnet-4");
    await userEvent.click(within(scopeDrawer).getByRole("button", { name: "新增" }));
    await userEvent.click(within(scopeDrawer).getByRole("button", { name: "儲存變更" }));
    await waitFor(() =>
      expect(api.calls("PUT", "/api/providers/anthropic/models")).toHaveLength(1),
    );
    expect(putModelsBody).toEqual({
      enabled_models: [{ id: "claude-sonnet-4" }],
      expected_scope_version: 0,
    });
    expect(queryClient.getQueryData(queryKeys.providerModels("anthropic", "llm"))).toBeUndefined();

    // 3) 刪除 DB provider 遇 409 in_use 顯示 used_by
    await userEvent.click(screen.getByRole("button", { name: "刪除：openrouter" }));
    const delDialog = await screen.findByRole("dialog", { name: "刪除 provider「openrouter」？" });
    await userEvent.click(within(delDialog).getByRole("button", { name: "刪除" }));
    expect(await within(delDialog).findByText(/profile:standard/)).toBeTruthy();
  });

  it("ASR provider 抽屜：default_model datalist 合併 enabled_models 與探索清單，變更 Base URL 清除過期探索建議", async () => {
    const dbAsr = {
      id: "my-asr",
      kind: "asr",
      type: "openai-compatible",
      defined_in: "database",
      editable: true,
      testable: true,
      base_url: "https://asr1.example.com/v1",
      default_model: "whisper-saved",
      has_api_key: true,
      api_key_last4: "4444",
      enabled_models: [{ id: "whisper-saved" }],
      model_scoping: true,
      version: 1,
      scope_version: 1,
      deprecations: [],
    };
    settingsApi({
      "GET /api/settings/providers": () => ({ providers: [...PROVIDERS, dbAsr] }),
      "POST /api/providers/discover-models": () => ({
        kind: "asr",
        provider_type: "openai-compatible",
        models: [{ id: "whisper-remote-1" }],
        latency_ms: 15,
      }),
    });
    await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "編輯：my-asr" }));
    const drawer = await screen.findByRole("dialog", { name: "編輯 my-asr" });
    const defaultModelInput = within(drawer).getByLabelText("預設轉錄模型") as HTMLInputElement;
    const readDatalist = () =>
      [
        ...document
          .getElementById(defaultModelInput.getAttribute("list")!)!
          .querySelectorAll("option"),
      ].map((o) => o.value);

    // 初始應已含既有的 enabled_models
    expect(readDatalist()).toEqual(["whisper-saved"]);

    // 探索後合併遠端模型
    await userEvent.click(within(drawer).getByRole("button", { name: "抓取可用模型" }));
    expect(await within(drawer).findByText("找到 1 個可用模型（15 ms）")).toBeTruthy();
    expect(readDatalist()).toEqual(["whisper-saved", "whisper-remote-1"]);

    // 手動新增模型也會納入建議
    await userEvent.type(within(drawer).getByLabelText("手動新增模型 ID"), "whisper-manual");
    await userEvent.click(within(drawer).getByRole("button", { name: "新增" }));
    expect(readDatalist()).toEqual(["whisper-saved", "whisper-manual", "whisper-remote-1"]);

    // 變更 Base URL 應清除過期的遠端探索結果，僅保留 enabled_models
    const urlInput = within(drawer).getByLabelText("Base URL");
    await userEvent.clear(urlInput);
    await userEvent.type(urlInput, "https://asr2.example.com/v1");
    await waitFor(() => expect(readDatalist()).toEqual(["whisper-saved", "whisper-manual"]));
  });

  it("GET /api/settings/providers 回 403/500 不被靜默吞掉", async () => {
    settingsApi({
      "GET /api/settings/providers": () => apiError(403, "forbidden", "缺少 admin 權限。"),
    });
    await openSection("services");
    const panel = (await screen.findByRole("heading", { name: "Provider 與測試連線" })).closest(
      ".settings-panel",
    ) as HTMLElement;
    expect(await within(panel).findByRole("alert")).toBeTruthy();
    expect(within(panel).getByText(/缺少 admin 權限/)).toBeTruthy();
  });

  it("測試連線：成功顯示延遲，帶 kind；command 只檢查不執行", async () => {
    const api = settingsApi({
      "POST /api/providers/{id}/test": (req) => ({
        ok: true,
        latency_ms: req.params.id === "whisperx" ? 0 : 123,
        message: "連線成功。",
      }),
    });
    await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "測試連線：anthropic" }));
    expect((await screen.findByRole("status")).textContent).toBe("連線成功（123 ms）。");
    expect(api.calls("POST", "/api/providers/anthropic/test").map((c) => c.url.search)).toEqual([
      "?kind=llm",
    ]);
    await userEvent.click(screen.getByRole("button", { name: "測試連線：whisperx" }));
    expect(await screen.findByText("找到指令且可以執行；沒有實際執行。")).toBeTruthy();
  });

  it("測試連線失敗：顯示訊息與建議動作（axe 無違規）", async () => {
    settingsApi({
      "POST /api/providers/{id}/test": () =>
        apiError(409, "needs_action", "LLM provider anthropic 沒有設定 API key。", {
          actions: ["設定 API key"],
        }),
    });
    await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "測試連線：anthropic" }));
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain(
      "LLM provider anthropic 沒有設定 API key。 建議動作：設定 API key。",
    );
    expect(screen.queryByRole("status")).toBeNull();
    await expectNoA11yViolations();
  });

  it("provider 失敗（502）：歸為可以重試", async () => {
    settingsApi({
      "POST /api/providers/{id}/test": () =>
        apiError(
          502,
          "upstream_failed",
          "provider anthropic 暫時無法使用（HTTP 503），請稍後再試。",
        ),
    });
    await openSection("services");
    await userEvent.click(await screen.findByRole("button", { name: "測試連線：anthropic" }));
    const alert = await screen.findByRole("alert");
    expect(alert.getAttribute("data-category")).toBe("retryable");
    expect(alert.textContent).toContain(
      "provider anthropic 暫時無法使用（HTTP 503），請稍後再試。",
    );
  });
});

describe("帳號與 Cookie", () => {
  it("上傳 cookie：送出後清空，顯示這次上傳的數量", async () => {
    let body: unknown;
    settingsApi({
      "POST /api/cookies": (req) => {
        body = req.body;
        return { platform: "youtube", cookies: 3, updated_at: "2026-11-23T01:02:03Z" };
      },
    });
    await openSection("accounts");
    const box = screen.getAllByLabelText("貼上 cookie")[0] as HTMLTextAreaElement;
    expect(box.getAttribute("autocomplete")).toBe("off");
    fireEvent.change(box, { target: { value: "SID=secret-cookie-value" } });
    await userEvent.click(screen.getByRole("button", { name: "上傳 YouTube cookie" }));
    expect(await screen.findByText(/已儲存 3 個 cookie/)).toBeTruthy();
    expect(body).toEqual({ platform: "youtube", content: "SID=secret-cookie-value" });
    expect(box.value).toBe("");
    expect(document.body.innerHTML).not.toContain("secret-cookie-value");
  });

  it("顯示每個平台的狀態；失效時提示並可以直接跳到重新上傳", async () => {
    settingsApi();
    await openSection("accounts");
    expect(await screen.findByText("可以使用：上傳之後成功使用過。")).toBeTruthy();
    expect(screen.getByText("已失效。")).toBeTruthy();
    const times = document.querySelectorAll("time");
    expect(times.length).toBe(6);
    expect(times[0]!.getAttribute("datetime")).toBe("2026-11-20T00:00:00Z");
    const callout = screen.getByText(/Bilibili 要求重新登入/).closest(".callout") as HTMLElement;
    await userEvent.click(
      within(callout).getByRole("button", { name: "重新上傳 Bilibili cookie" }),
    );
    expect(document.activeElement).toBe(screen.getAllByLabelText("貼上 cookie")[1]);
    await expectNoA11yViolations(document.body);
  });

  it("沒有上傳時只顯示尚未上傳；上傳後重新讀取狀態", async () => {
    let reads = 0;
    settingsApi({
      "GET /api/cookies": () => {
        reads++;
        return {
          cookies: [
            { platform: "youtube", state: "missing" },
            { platform: "bilibili", state: "missing" },
          ],
        };
      },
      "POST /api/cookies": () => ({
        platform: "youtube",
        cookies: 1,
        updated_at: "2026-11-23T01:02:03Z",
      }),
    });
    await openSection("accounts");
    expect(await screen.findByText("尚未上傳 YouTube cookie。")).toBeTruthy();
    expect(document.querySelectorAll("time").length).toBe(0);
    expect(reads).toBe(1);
    fireEvent.change(screen.getAllByLabelText("貼上 cookie")[0]!, { target: { value: "SID=x" } });
    await userEvent.click(screen.getByRole("button", { name: "上傳 YouTube cookie" }));
    await waitFor(() => expect(reads).toBe(2));
  });

  it("狀態讀不到時仍可以上傳", async () => {
    settingsApi({ "GET /api/cookies": () => apiError(403, "forbidden", "boom") });
    await openSection("accounts");
    expect(await screen.findByText("無法讀取 cookie 的狀態，仍然可以上傳。")).toBeTruthy();
    expect(screen.getByRole("button", { name: "上傳 YouTube cookie" })).toBeTruthy();
  });

  it("錯誤依 code 顯示原因與下一步", async () => {
    settingsApi({
      "POST /api/cookies": () => apiError(422, "cookie_missing_sessdata", "raw message"),
    });
    await openSection("accounts");
    const box = screen.getAllByLabelText("貼上 cookie")[1]!;
    fireEvent.change(box, { target: { value: "a=b" } });
    await userEvent.click(screen.getByRole("button", { name: "上傳 Bilibili cookie" }));
    expect(
      await screen.findByText("Bilibili cookie 缺少 SESSDATA。登入 Bilibili 後重新匯出 cookie。"),
    ).toBeTruthy();
  });
});

describe("MCP 與 Agent", () => {
  it("建立的 token 只在對話框顯示一次，關閉後畫面上就沒有了", async () => {
    let body: unknown;
    const writeText = vi.fn(() => Promise.resolve());
    Object.defineProperty(navigator, "clipboard", { configurable: true, value: { writeText } });
    settingsApi({
      "POST /api/tokens": (req) => {
        body = req.body;
        return {
          token: TOKEN,
          id: "t3",
          name: "bot",
          prefix: "nst_PL",
          scopes: ["agent"],
          created_at: "2026-11-23T00:00:00Z",
        };
      },
    });
    await openSection("agent");
    expect(await screen.findByText("claude-code")).toBeTruthy();
    expect(screen.getByText("已撤銷")).toBeTruthy();
    await userEvent.type(screen.getByLabelText("名稱"), "bot");
    await userEvent.click(screen.getByRole("button", { name: "建立 token" }));

    const dialog = await screen.findByRole("dialog", { name: "已建立 bot" });
    expect((within(dialog).getByLabelText("token") as HTMLInputElement).value).toBe(TOKEN);
    expect(body).toEqual({ name: "bot", scopes: ["agent"], expires_in: "90d" });
    await userEvent.click(within(dialog).getByRole("button", { name: "複製 token" }));
    expect(writeText).toHaveBeenCalledWith(TOKEN);
    expect(await within(dialog).findByText("已複製")).toBeTruthy();

    await userEvent.click(within(dialog).getByRole("button", { name: "關閉" }));
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(document.body.innerHTML).not.toContain(TOKEN);
    expect(localStorage.length).toBe(0);
  });

  it("撤銷要先確認", async () => {
    const api = settingsApi({ "DELETE /api/tokens/{id}": () => ({ revoked: true }) });
    await openSection("agent");
    await userEvent.click(await screen.findByRole("button", { name: "撤銷 claude-code" }));
    const dialog = await screen.findByRole("dialog", { name: "撤銷 claude-code？" });
    expect(
      within(dialog).getByText("撤銷後，使用這個 token 的程式會立即失去存取權。"),
    ).toBeTruthy();
    expect(api.calls("DELETE", "/api/tokens/{id}")).toHaveLength(0);
    await userEvent.click(within(dialog).getByRole("button", { name: "撤銷" }));
    await waitFor(() => expect(api.calls("DELETE", "/api/tokens/t1")).toHaveLength(1));
  });

  it("輪替要先確認，新的 token 只顯示一次（AUTH-R21、R22）", async () => {
    const api = settingsApi({
      "POST /api/tokens/{id}/rotate": () => ({ ...TOKENS.tokens[0], token: TOKEN }),
    });
    await openSection("agent");
    await userEvent.click(await screen.findByRole("button", { name: "輪替 claude-code" }));
    const dialog = await screen.findByRole("dialog", { name: "輪替 claude-code？" });
    expect(
      within(dialog).getByText("輪替後，舊的 token 會立即失效，請更新使用它的程式。"),
    ).toBeTruthy();
    expect(api.calls("POST", "/api/tokens/{id}/rotate")).toHaveLength(0);
    await userEvent.click(within(dialog).getByRole("button", { name: "輪替" }));
    await waitFor(() => expect(api.calls("POST", "/api/tokens/t1/rotate")).toHaveLength(1));
    const shown = await screen.findByRole("dialog", { name: "已輪替 claude-code" });
    expect(within(shown).getByDisplayValue(TOKEN)).toBeTruthy();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(document.body.innerHTML).not.toContain(TOKEN));
    expect(localStorage.length).toBe(0);
  });

  it("Agent 設定只送有填的欄位；422 逐欄位顯示", async () => {
    let body: unknown;
    settingsApi({
      "PUT /api/settings/{section}": (req) => {
        body = req.body;
        return apiError(422, "invalid_request", "設定不正確", {
          errors: [{ path: "agent.lease", message: "不是正確的時間長度。" }],
        });
      },
    });
    await openSection("agent");
    await userEvent.type(await screen.findByLabelText("租約時長"), "soon");
    await userEvent.click(screen.getByRole("button", { name: "儲存變更" }));
    expect(await screen.findByText("不是正確的時間長度。")).toBeTruthy();
    expect(screen.getByText("agent.lease")).toBeTruthy();
    expect(body).toEqual({ lease: "soon" });
  });
});

describe("登入：修改密碼", () => {
  it("目前的密碼錯誤時說明原因，欄位清空", async () => {
    settingsApi({
      "POST /api/auth/password": () => apiError(422, "invalid_password", "密碼不正確。"),
    });
    await openSection("login");
    const current = screen.getByLabelText("目前的密碼") as HTMLInputElement;
    expect(current.autocomplete).toBe("current-password");
    await userEvent.type(current, "wrong");
    await userEvent.type(screen.getByLabelText("新密碼"), "n1");
    await userEvent.type(screen.getByLabelText("再輸入一次新密碼"), "n1");
    await userEvent.click(screen.getByRole("button", { name: "修改密碼" }));
    expect(await screen.findByText(/目前的密碼不正確/)).toBeTruthy();
    expect(current.value).toBe("");
  });

  it("工作階段列表標出目前這個，其他的可以撤銷（先確認，AUTH-R20、R22）", async () => {
    const api = settingsApi({
      "DELETE /api/auth/sessions/{id}": () => new Response(null, { status: 204 }),
    });
    await openSection("login");
    expect(await screen.findByText("192.0.2.1")).toBeTruthy();
    expect(screen.getByText("（目前這個）")).toBeTruthy();
    // 只有一個撤銷按鈕：目前的 session 沒有
    const buttons = screen.getAllByRole("button", { name: "撤銷" });
    expect(buttons).toHaveLength(1);
    await userEvent.click(buttons[0]!);
    const dialog = await screen.findByRole("dialog", { name: "撤銷這個工作階段？" });
    expect(api.calls("DELETE", "/api/auth/sessions/{id}")).toHaveLength(0);
    await userEvent.click(within(dialog).getByRole("button", { name: "撤銷" }));
    await waitFor(() => expect(api.calls("DELETE", "/api/auth/sessions/s2")).toHaveLength(1));
  });

  it("兩次新密碼不同時不送出", async () => {
    const api = settingsApi();
    await openSection("login");
    await userEvent.type(screen.getByLabelText("目前的密碼"), "pw");
    await userEvent.type(screen.getByLabelText("新密碼"), "a");
    await userEvent.type(screen.getByLabelText("再輸入一次新密碼"), "b");
    await userEvent.click(screen.getByRole("button", { name: "修改密碼" }));
    expect(await screen.findByText("兩次輸入的新密碼不同。")).toBeTruthy();
    expect(api.calls("POST", "/api/auth/password")).toHaveLength(0);
  });

  it("成功時顯示 toast", async () => {
    let body: unknown;
    settingsApi({
      "POST /api/auth/password": (req) => {
        body = req.body;
        return { changed: true };
      },
    });
    await openSection("login");
    await userEvent.type(screen.getByLabelText("目前的密碼"), "pw");
    await userEvent.type(screen.getByLabelText("新密碼"), "pw2");
    await userEvent.type(screen.getByLabelText("再輸入一次新密碼"), "pw2");
    await userEvent.click(screen.getByRole("button", { name: "修改密碼" }));
    expect(await screen.findByText("已修改密碼，其他裝置已登出")).toBeTruthy();
    expect(body).toEqual({ current_password: "pw", new_password: "pw2" });
  });
});

describe("詞彙表與術語候選", () => {
  async function openChannel() {
    await openSection("glossary");
    await userEvent.type(await screen.findByLabelText("頻道"), "youtube:UC123");
    await userEvent.click(screen.getByRole("button", { name: "開啟頻道" }));
    return screen.findByRole("button", { name: "接受 码农高天" });
  }

  it("接受候選送 PATCH，並重新讀取頻道詞彙表", async () => {
    let body: unknown;
    const api = settingsApi({
      "PATCH /api/channels/{id}/term-candidates/{candidate}": (req) => {
        body = req.body;
        return { id: "c1", term: "码农高天", state: "accepted", item_id: "", created_at: "" };
      },
    });
    const accept = await openChannel();
    // design-language.md §8：提出時間與來源影音各自一行，不用「A · B · C」串接
    const row = accept.closest("li")!;
    expect(within(row).getByText(/^提出於 /)).toBeTruthy();
    expect(within(row).getByRole("link", { name: "來源影音" })).toBeTruthy();
    expect(row.textContent).not.toContain("·");
    await userEvent.click(accept);
    expect(await screen.findByText("已接受 码农高天，已加進頻道詞彙表")).toBeTruthy();
    expect(body).toEqual({ state: "accepted" });
    expect(api.calls("PATCH", "/api/channels/youtube%3AUC123/term-candidates/c1")).toHaveLength(1);
    await waitFor(() =>
      expect(api.calls("GET", "/api/glossaries/channel/youtube%3AUC123").length).toBeGreaterThan(1),
    );
  });

  it("409 term_candidate_decided：顯示已被處理，並重新整理列表", async () => {
    const api = settingsApi({
      "PATCH /api/channels/{id}/term-candidates/{candidate}": () =>
        apiError(409, "term_candidate_decided", "已經決定"),
    });
    await userEvent.click(await openChannel());
    expect(await screen.findByText(/「码农高天」已被處理/)).toBeTruthy();
    await waitFor(() =>
      expect(api.calls("GET", "/api/channels/{id}/term-candidates").length).toBeGreaterThan(1),
    );
  });

  it("儲存全域詞彙表：一行一個詞", async () => {
    let body: unknown;
    settingsApi({
      "PUT /api/glossaries/{scope}/{id}": (req) => {
        body = req.body;
        return { scope: "global", id: "default", terms: ["A", "B"], updated_at: null };
      },
    });
    await openSection("glossary");
    const box = (await screen.findAllByLabelText("詞彙（一行一個）"))[0]!;
    fireEvent.change(box, { target: { value: "A\n\n  B  \n" } });
    await userEvent.click(screen.getByRole("button", { name: "儲存詞彙表" }));
    expect(await screen.findByText("已儲存詞彙表（2 個詞）")).toBeTruthy();
    expect(body).toEqual({ terms: ["A", "B"] });
  });
});

describe("匯出與匯入", () => {
  function chooseFile(content: string, name = "conf.yaml") {
    const input = screen.getByLabelText("選擇 YAML 檔", { selector: "input" }) as HTMLInputElement;
    const file = new File([content], name, { type: "application/yaml" });
    return act(async () => {
      fireEvent.change(input, { target: { files: [file] } });
    });
  }

  it("匯入前先確認；422 時逐項顯示錯誤", async () => {
    let body: unknown;
    settingsApi({
      "POST /api/config/import": (req) => {
        body = req.body;
        return apiError(422, "invalid_request", "設定檔有錯誤", {
          errors: [
            {
              path: "profiles.notes.stages.correct.executor",
              message: "必須是 api、agent 或 off。",
            },
            { path: "default_profile", message: "沒有這個處理方案。" },
          ],
        });
      },
    });
    await openSection("config");
    await chooseFile("profiles: {}\n");
    await screen.findByText("已選擇 conf.yaml");
    await userEvent.click(screen.getByRole("button", { name: "匯入" }));
    const dialog = await screen.findByRole("dialog", { name: "匯入 conf.yaml？" });
    expect(body).toBeUndefined();
    await userEvent.click(within(dialog).getByRole("button", { name: "匯入" }));
    expect(await screen.findByText("必須是 api、agent 或 off。")).toBeTruthy();
    expect(screen.getByText("沒有這個處理方案。")).toBeTruthy();
    expect(screen.getByText("profiles.notes.stages.correct.executor")).toBeTruthy();
    expect(body).toEqual({ content: "profiles: {}\n" });
  });

  it("匯入成功列出變更", async () => {
    settingsApi({
      "POST /api/config/import": () => ({
        created: ["notes"],
        updated: [],
        unchanged: ["fast"],
        default_changed: true,
        default_profile: "notes",
      }),
    });
    await openSection("config");
    await chooseFile("x: 1\n");
    await userEvent.click(await screen.findByRole("button", { name: "匯入" }));
    await userEvent.click(
      within(await screen.findByRole("dialog")).getByRole("button", { name: "匯入" }),
    );
    expect(await screen.findByText("已改成 notes")).toBeTruthy();
    expect(screen.getByText("fast")).toBeTruthy();
  });

  it("匯出下載 YAML", async () => {
    const createObjectURL = vi.fn(() => "blob:x");
    const revokeObjectURL = vi.fn();
    Object.assign(URL, { createObjectURL, revokeObjectURL });
    const click = vi.spyOn(HTMLAnchorElement.prototype, "click").mockImplementation(() => {});
    settingsApi({
      "GET /api/config/export": () => ({ content: "profiles: {}\n", profiles: ["notes"] }),
    });
    await openSection("config");
    await userEvent.click(screen.getByRole("button", { name: "匯出 YAML" }));
    expect(await screen.findByText("已匯出：notes")).toBeTruthy();
    expect(click).toHaveBeenCalled();
    await waitFor(() => expect(revokeObjectURL).toHaveBeenCalledWith("blob:x"), { timeout: 3000 });
    click.mockRestore();
  });
});

describe("系統", () => {
  it("顯示工具狀態；更新 yt-dlp 後顯示新版本", async () => {
    settingsApi({
      "POST /api/tools/yt-dlp/update": () => ({
        version: "2026.11.08",
        rolled_back: false,
        skipped: false,
        pinned: "",
        previous: "2026.10.01",
        message: "",
      }),
    });
    await openSection("system");
    expect(await screen.findByText("無法使用：找不到 ffmpeg")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "更新 yt-dlp" }));
    expect((await screen.findAllByText("已更新到 2026.11.08")).length).toBeGreaterThan(0);
  });

  it("顯示程式、schema 與工具的版本，以及總覽的磁碟用量（OPS-R22、LIB-R22）", async () => {
    settingsApi({
      "GET /api/overview": () => ({
        disk: {
          data_bytes: 2 * 1024 ** 3,
          media_bytes: null,
          artifacts_bytes: null,
          uploads_bytes: null,
          free_bytes: 50 * 1024 ** 3,
          measured_at: null,
        },
      }),
    });
    await openSection("system");
    const row = (await screen.findByRole("rowheader", { name: "yt-dlp" })).closest("tr")!;
    expect(within(row).getByText("2026.11.01")).toBeTruthy();
    const ff = screen.getByRole("rowheader", { name: "ffmpeg" }).closest("tr")!;
    expect(within(ff).getByText("不知道")).toBeTruthy();
    expect(screen.getByText("1.4.0")).toBeTruthy();
    expect(screen.getByText("42")).toBeTruthy();
    expect(await screen.findByText(/資料佔用 2(\.0)? GB，可用空間 50(\.0)? GB/)).toBeTruthy();
    expect(screen.queryByText(/後端還沒有提供（磁碟用量/)).toBeNull();
    expect(screen.queryByText(/版本號：後端還沒有提供/)).toBeNull();
  });

  it("讀不到總覽時只有磁碟用量那一行說明，其他照常顯示", async () => {
    settingsApi({ "GET /api/overview": () => apiError(403, "forbidden", "權限不足") });
    await openSection("system");
    expect(await screen.findByText(/讀不到磁碟用量/)).toBeTruthy();
    expect(screen.getByText("1.4.0")).toBeTruthy();
  });

  it("磁碟用量還沒統計時寫「還在統計中」", async () => {
    settingsApi({
      "GET /api/overview": () => ({
        disk: {
          data_bytes: null,
          media_bytes: null,
          artifacts_bytes: null,
          uploads_bytes: null,
          free_bytes: null,
          measured_at: null,
        },
      }),
    });
    await openSection("system");
    expect(await screen.findByText("還在統計中")).toBeTruthy();
  });
});

describe("語言與外觀", () => {
  it("語言分區送出完整的區段", async () => {
    let body: unknown;
    settingsApi({
      "PUT /api/settings/{section}": (req) => {
        body = req.body;
        return req.body;
      },
    });
    await openSection("language");
    const targets = await screen.findByLabelText("預設目標語言");
    await userEvent.clear(targets);
    await userEvent.type(targets, "zh-Hant-TW, en");
    await userEvent.click(screen.getByRole("button", { name: "第 2 條上移" }));
    await userEvent.click(screen.getByRole("button", { name: "儲存變更" }));
    await waitFor(() =>
      expect(body).toEqual({
        ...LANGUAGE,
        targets: ["zh-Hant-TW", "en"],
        caption_priority: [
          { lang: "original", kind: "auto" },
          { lang: "original", kind: "manual" },
        ],
      }),
    );
  });

  it("外觀分區與導覽底部的主題切換是同一個值", async () => {
    settingsApi();
    await openSection("appearance");
    await userEvent.click(screen.getByRole("radio", { name: "深色" }));
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect((screen.getByLabelText("主題", { selector: "select" }) as HTMLSelectElement).value).toBe(
      "dark",
    );
    await userEvent.click(screen.getByRole("radio", { name: "跟隨系統" }));
    expect(document.documentElement.dataset.theme).toBeUndefined();
  });
});

describe("介面密度（design-language.md §5.5）", () => {
  it("選緊湊時套用 data-density 並記在這個瀏覽器；回到舒適時移除（axe 無違規）", async () => {
    settingsApi();
    const { container } = await openSection("appearance");
    const comfortable = screen.getByRole("radio", { name: "舒適（預設）" }) as HTMLInputElement;
    expect(comfortable.checked).toBe(true);
    await userEvent.click(screen.getByRole("radio", { name: "緊湊" }));
    expect(document.documentElement.dataset.density).toBe("compact");
    expect(localStorage.getItem("notesteme.density")).toBe("compact");
    await expectNoA11yViolations(container);
    await userEvent.click(comfortable);
    expect(document.documentElement.dataset.density).toBeUndefined();
    expect(localStorage.getItem("notesteme.density")).toBeNull();
  });

  it("緊湊只改列與儲存格的上下留白：不改字級、token 與按鈕大小", () => {
    // 去掉註解再看宣告
    const densityCss = readFileSync("src/styles/density.css", "utf8").replace(
      /\/\*[\s\S]*?\*\//g,
      "",
    );
    const decls = [...densityCss.matchAll(/([\w-]+)\s*:/g)]
      .map((m) => m[1])
      .filter((p) => p !== "root" && p !== "compact");
    expect(new Set(decls)).toEqual(new Set(["padding-block"]));
    expect(densityCss).not.toMatch(/--space-\d+\s*:/);
  });
});

describe("書籤小工具（ENTRY-R1）", () => {
  it("連結是依目前 origin 產生的 bookmarklet，在這個頁面點擊不執行", async () => {
    settingsApi();
    await openSection("bookmarklet");
    const link = await screen.findByRole("link", { name: "加到 Notesteme" });
    await waitFor(() =>
      expect(link.getAttribute("href")).toBe(
        `javascript:(()=>{window.open('${window.location.origin}/add?url='+encodeURIComponent(location.href),'_blank','noopener')})()`,
      ),
    );
    const ev = new MouseEvent("click", { bubbles: true, cancelable: true });
    link.dispatchEvent(ev);
    expect(ev.defaultPrevented).toBe(true);
    expect(screen.getByText(`${window.location.origin}/add?url={url}`)).toBeTruthy();
  });
});
