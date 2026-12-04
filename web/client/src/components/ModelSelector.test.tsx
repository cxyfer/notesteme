import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { describe, expect, it } from "vitest";

import { expectNoA11yViolations } from "../test/axe";
import { apiError, mockApi } from "../test/mockApi";
import { ModelSelector } from "./ModelSelector";

function renderWithQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

function StatefulModelSelector(
  props: Omit<Parameters<typeof ModelSelector>[0], "value" | "onChange"> & { initial?: string },
) {
  const [val, setVal] = useState(props.initial ?? "");
  return <ModelSelector {...props} value={val} onChange={setVal} />;
}

describe("ModelSelector", () => {
  it("四態文案：scoped 不在清單顯示 outOfScope、unscoped 顯示 custom、無清單顯示 fallbackHint（axe 無違規）", async () => {
    mockApi({
      "GET /api/providers": () => ({
        providers: [
          {
            id: "openai",
            kind: "llm",
            type: "openai",
            defined_in: "builtin",
            editable: false,
            testable: true,
            deprecations: [],
            enabled_models: [{ id: "gpt-4.1" }],
            model_scoping: true,
          },
          {
            id: "anthropic",
            kind: "llm",
            type: "anthropic",
            defined_in: "builtin",
            editable: false,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
          {
            id: "broken",
            kind: "llm",
            type: "openai",
            defined_in: "database",
            editable: true,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
        ],
      }),
      "GET /api/providers/{id}/models": (req) => {
        if (req.params.id === "openai") {
          return {
            provider: "openai",
            kind: "llm",
            models: [{ id: "gpt-4.1", display_name: "GPT 4.1" }],
            cached: false,
            scoped: true,
          };
        }
        if (req.params.id === "anthropic") {
          return {
            provider: "anthropic",
            kind: "llm",
            models: [{ id: "claude-sonnet-4" }],
            cached: false,
            scoped: false,
          };
        }
        return apiError(409, "needs_action", "no key");
      },
    });

    // 1) scoped === true 且值不在清單 → outOfScopeOption + outOfScopeHint
    const view = renderWithQuery(
      <StatefulModelSelector label="模型" provider="openai" initial="legacy-model" />,
    );
    const select = (await screen.findByRole("combobox", { name: "模型" })) as HTMLSelectElement;
    expect(select.value).toBe("legacy-model");
    expect(screen.getByRole("option", { name: "legacy-model（不在目前啟用清單中）" })).toBeTruthy();
    expect(screen.getByText(/此模型目前不在該 provider 的啟用清單中/)).toBeTruthy();
    await expectNoA11yViolations(view.container);
    view.unmount();

    // 2) scoped === false 且值不在清單 → customOption，不誤標 outOfScopeHint
    const view2 = renderWithQuery(
      <StatefulModelSelector label="模型" provider="anthropic" initial="custom-claude" />,
    );
    await screen.findByRole("combobox", { name: "模型" });
    expect(screen.getByRole("option", { name: "custom-claude（自訂模型）" })).toBeTruthy();
    expect(screen.queryByText(/不在該 provider 的啟用清單中/)).toBeNull();
    view2.unmount();

    // 3) 失敗／空清單 → fallbackHint
    renderWithQuery(<StatefulModelSelector label="模型" provider="broken" />);
    expect(await screen.findByText(/無法取得模型清單/)).toBeTruthy();
  });

  it("載入中聚焦鎖定 manualMode 不失焦，且手動切換時焦點歸位、disabled 停用切換鈕", async () => {
    let resolveModels!: (v: unknown) => void;
    const pendingModels = new Promise((r) => {
      resolveModels = r;
    });
    mockApi({
      "GET /api/providers": () => ({
        providers: [
          {
            id: "openai",
            kind: "llm",
            type: "openai",
            defined_in: "builtin",
            editable: false,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
        ],
      }),
      "GET /api/providers/{id}/models": () => pendingModels,
    });

    renderWithQuery(<StatefulModelSelector label="模型" provider="openai" required />);
    const input = screen.getByLabelText("模型") as HTMLInputElement;
    expect(input.tagName).toBe("INPUT");
    expect(input.required).toBe(true);
    // 載入中提示
    expect(await screen.findByText("正在載入模型清單…")).toBeTruthy();

    // 載入中使用者聚焦並輸入 → 鎖定 manualMode
    input.focus();
    fireEvent.focus(input);
    fireEvent.change(input, { target: { value: "my-draft" } });
    expect(document.activeElement).toBe(input);

    // 非同步清單抵達後不卸載 input、不失焦
    resolveModels({
      provider: "openai",
      kind: "llm",
      models: [{ id: "gpt-4.1" }],
      cached: false,
      scoped: false,
    });
    const switchToSelect = await screen.findByRole("button", { name: "改從清單選擇" });
    expect(document.activeElement).toBe(input);
    expect(input.value).toBe("my-draft");

    // 切換為清單選擇後焦點歸位到 select
    await userEvent.click(switchToSelect);
    const select = screen.getByLabelText("模型") as HTMLSelectElement;
    expect(select.tagName).toBe("SELECT");
    expect(document.activeElement).toBe(select);

    // 切回手動輸入後焦點歸位到 input
    await userEvent.click(screen.getByRole("button", { name: "改用手動輸入模型 ID" }));
    const inputAgain = screen.getByLabelText("模型") as HTMLInputElement;
    expect(inputAgain.tagName).toBe("INPUT");
    expect(document.activeElement).toBe(inputAgain);
  });

  it("disabled 同步停用切換按鈕", async () => {
    mockApi({
      "GET /api/providers": () => ({ providers: [] }),
      "GET /api/providers/{id}/models": () => ({
        provider: "openai",
        kind: "llm",
        models: [{ id: "gpt-4.1" }],
        cached: false,
        scoped: false,
      }),
    });
    renderWithQuery(<StatefulModelSelector label="模型" provider="openai" disabled />);
    const select = (await screen.findByRole("combobox", { name: "模型" })) as HTMLSelectElement;
    expect(select.disabled).toBe(true);
    const toggle = screen.getByRole("button", { name: "改用手動輸入模型 ID" }) as HTMLButtonElement;
    await waitFor(() => expect(toggle.disabled).toBe(true));
  });
});
