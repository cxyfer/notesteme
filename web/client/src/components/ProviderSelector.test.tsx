import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it } from "vitest";

import { expectNoA11yViolations } from "../test/axe";
import { apiError, mockApi } from "../test/mockApi";
import { ProviderSelector } from "./ProviderSelector";

function renderWithQuery(ui: React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={qc}>{ui}</QueryClientProvider>);
}

function StatefulProviderSelector(
  props: Omit<Parameters<typeof ProviderSelector>[0], "value" | "onChange"> & { initial?: string },
) {
  const [val, setVal] = useState(props.initial ?? "");
  return <ProviderSelector {...props} value={val} onChange={setVal} />;
}

describe("ProviderSelector", () => {
  it("依 kind 與實際 type 過濾 Gemini，並保留未知已存值（axe 無違規）", async () => {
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
          {
            id: "custom-gem",
            kind: "llm",
            type: "gemini",
            defined_in: "database",
            editable: true,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
          {
            id: "groq",
            kind: "asr",
            type: "groq",
            defined_in: "builtin",
            editable: false,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
        ],
      }),
    });

    const view = renderWithQuery(
      <StatefulProviderSelector
        label="Provider"
        kind="llm"
        allowGemini={false}
        initial="removed-provider"
      />,
    );
    await screen.findByRole("option", { name: "openai" });
    const select = screen.getByLabelText("Provider") as HTMLSelectElement;
    const values = [...select.options].map((o) => o.value);
    expect(values).toEqual(["", "removed-provider", "openai"]);
    expect(screen.getByRole("option", { name: "removed-provider（不在目前目錄中）" })).toBeTruthy();
    await expectNoA11yViolations(view.container);
    view.unmount();

    // allowGemini=true 時納入 type=gemini（即使是自訂 id）
    renderWithQuery(<StatefulProviderSelector label="Provider" kind="llm" allowGemini />);
    await screen.findByRole("option", { name: "custom-gem" });
    const select2 = screen.getByLabelText("Provider") as HTMLSelectElement;
    expect([...select2.options].map((o) => o.value)).toEqual(["", "openai", "custom-gem"]);
  });

  it("目錄載入失敗時自動降級為 TextField + KNOWN_PROVIDERS datalist，載入中聚焦鎖定不失焦", async () => {
    mockApi({
      "GET /api/providers": () => apiError(500, "internal_error", "boom"),
    });
    const view = renderWithQuery(<StatefulProviderSelector label="Provider" kind="llm" />);
    const input = screen.getByLabelText("Provider") as HTMLInputElement;
    expect(input.tagName).toBe("INPUT");
    const listId = input.getAttribute("list");
    expect(listId).toBeTruthy();
    const opts = [...document.getElementById(listId!)!.querySelectorAll("option")].map(
      (o) => o.value,
    );
    expect(opts).toEqual(["anthropic", "openai"]);
    view.unmount();

    // 載入中聚焦鎖定 manualMode
    let resolveCatalog!: (v: unknown) => void;
    const pendingCatalog = new Promise((r) => {
      resolveCatalog = r;
    });
    mockApi({ "GET /api/providers": () => pendingCatalog });
    renderWithQuery(<StatefulProviderSelector label="Provider" kind="llm" />);
    const pendingInput = screen.getByLabelText("Provider") as HTMLInputElement;
    pendingInput.focus();
    fireEvent.focus(pendingInput);
    fireEvent.change(pendingInput, { target: { value: "open" } });

    resolveCatalog({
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
    });
    await new Promise((r) => setTimeout(r, 20));
    expect(document.activeElement).toBe(pendingInput);
    expect(pendingInput.value).toBe("open");
  });

  it("目錄已載入時可切換手動輸入並還原焦點，且 extraProviders 遵守 allowGemini 過濾", async () => {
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
          {
            id: "custom-gem",
            kind: "llm",
            type: "gemini",
            defined_in: "database",
            editable: true,
            testable: true,
            deprecations: [],
            enabled_models: [],
            model_scoping: false,
          },
        ],
      }),
    });

    renderWithQuery(
      <StatefulProviderSelector
        label="Provider"
        kind="llm"
        allowGemini={false}
        allowManualFallback
        extraProviders={["custom-gem", "gemini", "legacy-openai"]}
      />,
    );
    await screen.findByRole("option", { name: "openai" });
    const select = screen.getByLabelText("Provider") as HTMLSelectElement;
    // extraProviders 中的 custom-gem（目錄 type=gemini）與 gemini 皆應被 allowGemini=false 過濾，但保留 legacy-openai
    expect([...select.options].map((o) => o.value)).toEqual(["", "openai", "legacy-openai"]);

    // 切換為手動輸入並驗證焦點自動移到 input
    fireEvent.click(screen.getByRole("button", { name: "改用手動輸入 provider" }));
    const manualInput = screen.getByLabelText("Provider") as HTMLInputElement;
    expect(manualInput.tagName).toBe("INPUT");
    expect(document.activeElement).toBe(manualInput);
    fireEvent.change(manualInput, { target: { value: "my-custom-provider" } });
    expect(manualInput.value).toBe("my-custom-provider");
    // datalist 同樣不應包含被禁止的 Gemini provider
    const listOpts = [
      ...document.getElementById(manualInput.getAttribute("list")!)!.querySelectorAll("option"),
    ].map((o) => o.value);
    expect(listOpts).not.toContain("custom-gem");
    expect(listOpts).not.toContain("gemini");
    expect(listOpts).toContain("legacy-openai");

    // 切回下拉清單並驗證焦點回到 select
    fireEvent.click(screen.getByRole("button", { name: "改從清單選擇" }));
    const selectBack = screen.getByLabelText("Provider") as HTMLSelectElement;
    expect(selectBack.tagName).toBe("SELECT");
    expect(document.activeElement).toBe(selectBack);
  });
});
