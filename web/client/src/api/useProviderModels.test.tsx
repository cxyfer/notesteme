import { QueryClientProvider } from "@tanstack/react-query";
import { renderHook, waitFor } from "@testing-library/react";
import type { ReactNode } from "react";
import { describe, expect, it } from "vitest";

import { apiError, mockApi } from "../test/mockApi";
import { createQueryClient } from "./queryClient";
import { useProviderModels } from "./useProviderModels";

function wrapper() {
  const qc = createQueryClient();
  return ({ children }: { children: ReactNode }) => (
    <QueryClientProvider client={qc}>{children}</QueryClientProvider>
  );
}

describe("useProviderModels", () => {
  it("空白 provider 不發請求並回傳空陣列", () => {
    const api = mockApi({});
    const { result } = renderHook(() => useProviderModels("   "), { wrapper: wrapper() });
    expect(result.current).toEqual([]);
    expect(api.calls("GET", "/api/providers/{id}/models")).toHaveLength(0);
  });

  it("選定 provider 時依 kind=llm 取得模型建議", async () => {
    const api = mockApi({
      "GET /api/providers/{id}/models": (req) => ({
        provider: req.params.id,
        kind: req.url.searchParams.get("kind") ?? "llm",
        models: [
          { id: "claude-sonnet-4-20250514", display_name: "Claude Sonnet 4" },
          { id: "claude-3-5-haiku", deprecated: true },
        ],
        cached: false,
      }),
    });
    const { result } = renderHook(() => useProviderModels("anthropic"), { wrapper: wrapper() });
    await waitFor(() => expect(result.current).toHaveLength(2));
    expect(result.current).toEqual([
      { id: "claude-sonnet-4-20250514", display_name: "Claude Sonnet 4" },
      { id: "claude-3-5-haiku", deprecated: true },
    ]);
    expect(api.calls("GET", "/api/providers/anthropic/models")[0]?.url.search).toBe("?kind=llm");
  });

  it("缺 API key（409）或網路錯誤時 fail-soft 回傳空陣列", async () => {
    mockApi({
      "GET /api/providers/{id}/models": (req) =>
        req.params.id === "missing-key"
          ? apiError(409, "needs_action", "沒有設定 API key")
          : Promise.reject(new TypeError("Failed to fetch")),
    });
    const w = wrapper();
    const { result: r1 } = renderHook(() => useProviderModels("missing-key"), { wrapper: w });
    const { result: r2 } = renderHook(() => useProviderModels("offline"), { wrapper: w });
    await waitFor(() => expect(r1.current).toEqual([]));
    expect(r2.current).toEqual([]);
  });

  it("重抓失敗時不保留舊金鑰的模型清單", async () => {
    let fail = false;
    mockApi({
      "GET /api/providers/{id}/models": () =>
        fail
          ? apiError(409, "needs_action", "沒有設定 API key")
          : { provider: "openai", kind: "llm", models: [{ id: "gpt-4.1" }], cached: false },
    });
    const qc = createQueryClient();
    const w = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result } = renderHook(() => useProviderModels("openai"), { wrapper: w });
    await waitFor(() => expect(result.current).toEqual([{ id: "gpt-4.1" }]));

    fail = true;
    await qc.invalidateQueries({ queryKey: ["provider-models"] });
    await waitFor(() => expect(result.current).toEqual([]));
  });

  it("非 stages.note 場景抑制 Gemini 模型建議（GEM-R1）", async () => {
    const api = mockApi({
      "GET /api/providers/{id}/models": (req) => ({
        provider: req.params.id,
        kind: "llm",
        models: [{ id: "gemini-2.5-flash" }],
        cached: false,
      }),
    });
    const qc = createQueryClient();
    qc.setQueryData(["providers"], {
      providers: [{ id: "my-gem", type: "gemini", kind: "llm" }],
    });
    const w = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={qc}>{children}</QueryClientProvider>
    );
    const { result: blockedBuiltin } = renderHook(() => useProviderModels("gemini"), {
      wrapper: w,
    });
    const { result: blockedCustom } = renderHook(() => useProviderModels("my-gem"), { wrapper: w });
    expect(blockedBuiltin.current).toEqual([]);
    expect(blockedCustom.current).toEqual([]);
    expect(api.calls("GET", "/api/providers/{id}/models")).toHaveLength(0);

    const { result: allowedNote } = renderHook(
      () => useProviderModels("gemini", { allowGemini: true }),
      { wrapper: w },
    );
    await waitFor(() => expect(allowedNote.current).toEqual([{ id: "gemini-2.5-flash" }]));
  });
});
