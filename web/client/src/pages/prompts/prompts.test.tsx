import { fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { expectNoA11yViolations } from "../../test/axe";
import { item } from "../../test/fixtures";
import { apiError, json, mockApi } from "../../test/mockApi";
import { expectHeaderAction } from "../../test/pageHead";
import { renderRoute, signIn } from "../../test/render";
import { profile, promptSummary, promptVersion } from "../../test/tuneFixtures";
import { groupOf, scanVariables } from "./promptModel";

describe("Prompt：模型", () => {
  it("依 kind 分組，不認得的歸入其他", () => {
    expect(groupOf("segment")).toBe("segment");
    expect(groupOf("frames.select")).toBe("frames");
    expect(groupOf("note_map")).toBe("note");
    expect(groupOf("chapters")).toBe("other");
    expect(groupOf("something-new")).toBe("other");
  });

  it("變數：已知、未定義、格式錯誤、未關閉（與後端規則一致）", () => {
    const body = "{{ title }} {{nope}} {{a b}} {{glossary}} {{oops";
    const { tokens, issues } = scanVariables(body);
    expect(tokens.map((t) => [t.name, t.known])).toEqual([
      ["title", true],
      ["nope", false],
      ["glossary", true],
    ]);
    expect(issues.map((i) => [i.kind, i.name])).toEqual([
      ["undefined", "nope"],
      ["invalid", "a b"],
      ["unclosed", ""],
    ]);
    expect(body.slice(issues[0]!.from, issues[0]!.to)).toBe("{{nope}}");
  });
});

const mine = promptSummary("my-correct", { default_version: 2, latest_version: 2 });

function promptsApi(extra: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    "GET /api/prompts": () => ({
      prompts: [
        promptSummary("correct-default", { builtin: true }),
        promptSummary("segment-default", { builtin: true, kind: "segment" }),
        promptSummary("my-chapters", { kind: "chapters" }),
        mine,
      ],
    }),
    "GET /api/prompts/{id}/versions": (req) =>
      req.params.id === "my-correct"
        ? {
            id: "my-correct",
            versions: [
              promptVersion(1, "校對 {{title}}"),
              promptVersion(2, "只修正錯字。{{glossary}}"),
            ],
          }
        : req.params.id === "correct-default"
          ? { id: "correct-default", versions: [promptVersion(1, "內建 {{glossary}}")] }
          : apiError(404, "not_found", "找不到"),
    "GET /api/profiles": () => ({
      profiles: [
        profile("standard", { config: { stages: { correct: { prompt: "my-correct@2" } } } }),
      ],
    }),
    "GET /api/items": () => ({ items: [item(1, { id: "item-1", title: "第一部" })], total: 1 }),
    ...extra,
  });
}

async function openEditor(id = "my-correct") {
  signIn();
  const r = renderRoute(`/prompts/${id}`);
  await screen.findByRole("heading", { level: 1, name: id });
  await screen.findByRole("group", { name: "版本" });
  return r;
}

/** CodeMirror 的編輯區（contenteditable，由 aria-labelledby 取名） */
function editor() {
  return screen.getByRole("textbox", { name: /內容（v\d+）/ });
}

/** 取代編輯器全部內容（jsdom 沒有排版，直接改 DOM 讓 CodeMirror 讀取變更） */
async function typeInEditor(text: string) {
  const el = editor();
  el.textContent = text;
  await waitFor(() => expect(el.textContent).toBe(text));
}

describe("Prompt 庫：列表", () => {
  it("依用途分組，顯示目前版本與使用中的處理方案（axe 無違規）", async () => {
    promptsApi();
    signIn();
    const { container } = renderRoute("/prompts");
    await expectHeaderAction("新增 prompt");
    const correct = within(
      (await screen.findByRole("heading", { name: "校正" })).closest("section")!,
    );
    expect(correct.getByRole("link", { name: "correct-default" })).toBeTruthy();
    expect(await correct.findByRole("link", { name: "standard" })).toBeTruthy();
    expect(
      within(screen.getByRole("heading", { name: "分段" }).closest("section")!).getByText(
        "segment-default",
      ),
    ).toBeTruthy();
    expect(
      within(screen.getByRole("heading", { name: "其他" }).closest("section")!).getByText(
        "my-chapters",
      ),
    ).toBeTruthy();
    await expectNoA11yViolations(container);
  });
});

describe("Prompt 庫：編輯", () => {
  it("顯示預設版本的內容，變數清單與版本列（axe 無違規）", async () => {
    promptsApi();
    const { container } = await openEditor();
    expect(screen.getByRole("button", { name: "v2（使用中）" }).getAttribute("aria-pressed")).toBe(
      "true",
    );
    expect(editor().textContent).toContain("只修正錯字。");
    expect(screen.getByText("glossary")).toBeTruthy();
    await expectNoA11yViolations(container);
  });

  it("內建的 prompt 唯讀，只能另存為新的 prompt", async () => {
    promptsApi();
    await openEditor("correct-default");
    expect(editor().getAttribute("aria-readonly")).toBe("true");
    expect(editor().getAttribute("contenteditable")).toBe("false");
    expect(screen.queryByRole("button", { name: "另存新版本" })).toBeNull();
    expect(screen.queryByRole("button", { name: "刪除 prompt" })).toBeNull();
    expect(screen.getByRole("button", { name: "另存為新的 prompt" })).toBeTruthy();
  });

  it("另存新版本：未定義的變數先擋下，修正後送出並提示「已存為 v3」", async () => {
    const api = promptsApi({
      "POST /api/prompts/{id}/versions": (req) =>
        json(201, { id: "my-correct", version: 3, sha256: "x", body: req.body }),
    });
    await openEditor();
    const save = screen.getByRole("button", { name: "另存新版本" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    await typeInEditor("修正 {{nope}}");
    expect(await screen.findByText(/未定義的變數「nope」/)).toBeTruthy();
    expect(save.disabled).toBe(true);
    await typeInEditor("修正 {{title}}");
    await waitFor(() => expect(save.disabled).toBe(false));
    await userEvent.click(save);
    expect(await screen.findByText("已存為 v3")).toBeTruthy();
    expect(
      JSON.parse(String(api.calls("POST", "/api/prompts/my-correct/versions")[0]!.init.body)),
    ).toEqual({
      body: "修正 {{title}}",
    });
  });

  it("設為預設：送出選擇的版本", async () => {
    const api = promptsApi({
      "POST /api/prompts/{id}/default": () => ({ id: "my-correct", default_version: 1 }),
    });
    await openEditor();
    const setDefault = screen.getByRole("button", { name: "設為預設" }) as HTMLButtonElement;
    expect(setDefault.disabled).toBe(true);
    await userEvent.click(screen.getByRole("button", { name: "v1" }));
    expect(editor().textContent).toContain("校對");
    await userEvent.click(setDefault);
    expect(await screen.findByText("已設為預設")).toBeTruthy();
    expect(
      JSON.parse(String(api.calls("POST", "/api/prompts/my-correct/default")[0]!.init.body)),
    ).toEqual({
      version: 1,
    });
  });

  it("刪除：先確認；仍被使用時列出使用者，不刪除", async () => {
    const api = promptsApi({
      "DELETE /api/prompts/{id}": () =>
        apiError(409, "prompt_in_use", "仍被使用", {
          used_by: ["standard", "settings", "channel:youtube:UC1", "item:yt:abc"],
        }),
    });
    await openEditor();
    await userEvent.click(screen.getByRole("button", { name: "刪除 prompt" }));
    const dialog = await screen.findByRole("dialog", { name: "刪除 my-correct？" });
    expect(within(dialog).getByText(/2 個版本，無法復原/)).toBeTruthy();
    await userEvent.click(within(dialog).getByRole("button", { name: "永久刪除" }));
    expect(await within(dialog).findByText(/仍被使用，所以沒有刪除/)).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "處理方案 standard" })).toBeTruthy();
    expect(within(dialog).getByText("全域設定（步驟）")).toBeTruthy();
    expect(within(dialog).getByText("頻道覆寫 youtube:UC1")).toBeTruthy();
    expect(within(dialog).getByRole("link", { name: "影音覆寫 yt:abc" })).toBeTruthy();
    expect(within(dialog).queryByRole("button", { name: "永久刪除" })).toBeNull();
    expect(api.calls("DELETE", "/api/prompts/my-correct")).toHaveLength(1);
  });

  it("刪除成功後回到列表", async () => {
    promptsApi({ "DELETE /api/prompts/{id}": () => new Response(null, { status: 204 }) });
    const { router } = await openEditor();
    await userEvent.click(screen.getByRole("button", { name: "刪除 prompt" }));
    await userEvent.click(await screen.findByRole("button", { name: "永久刪除" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/prompts"));
    expect(await screen.findByText("已刪除 my-correct")).toBeTruthy();
  });

  async function fillRun() {
    await screen.findByRole("option", { name: "第一部" });
    const panel = within(screen.getByRole("heading", { name: "試跑" }).closest("section")!);
    await userEvent.selectOptions(panel.getByLabelText("影音"), "item-1");
    fireEvent.change(panel.getByLabelText("範圍開始"), { target: { value: "06:00" } });
    fireEvent.change(panel.getByLabelText("範圍結束"), { target: { value: "08:00" } });
    fireEvent.change(panel.getByLabelText("Provider"), { target: { value: "anthropic" } });
    fireEvent.change(panel.getByLabelText("模型"), { target: { value: "m1" } });
    return panel;
  }

  it("試跑：以差異模式顯示輸出與驗證結果，花費未知時明說", async () => {
    const api = promptsApi({
      "POST /api/prompts/playground": () => ({
        stage: "correct",
        prompt: { id: "my-correct", version: 2, sha256: "x" },
        cues: 1,
        output: [
          {
            index: 0,
            start_ms: 385000,
            end_ms: 388000,
            text: "比如說 daily",
            original: "比如说daily",
          },
        ],
        validation: { passed: true, errors: [] },
        usage: { input_tokens: 120, output_tokens: 30 },
        estimate_usd: null,
      }),
    });
    await openEditor();
    const panel = await fillRun();
    await userEvent.click(panel.getByRole("button", { name: "試跑" }));
    expect(await panel.findByText("驗證通過：1 句")).toBeTruthy();
    expect(panel.getByText("06:25")).toBeTruthy();
    expect(panel.getByText(/計價表沒有這個模型的價格/)).toBeTruthy();
    const del = panel.getByText((_, el) => el?.tagName === "DEL");
    expect(del.textContent).toBe("刪除：说");
    expect(JSON.parse(String(api.calls("POST", "/api/prompts/playground")[0]!.init.body))).toEqual({
      prompt: "my-correct@2",
      item: "item-1",
      from: "06:00",
      to: "08:00",
      provider: "anthropic",
      model: "m1",
    });
  });

  it("試跑：這個類型還不能試跑（501）時說明原因", async () => {
    promptsApi({
      "POST /api/prompts/playground": () =>
        apiError(501, "not_implemented", "這個類型的試跑尚未開放"),
    });
    await openEditor();
    const panel = await fillRun();
    await userEvent.click(panel.getByRole("button", { name: "試跑" }));
    expect(await panel.findByText(/還不能試跑（這個類型的試跑尚未開放）/)).toBeTruthy();
  });

  it("試跑：segment 可試跑並顯示斷句結果（無原文差異）", async () => {
    const api = promptsApi({
      "GET /api/prompts/{id}/versions": () => ({
        id: "segment-default",
        versions: [promptVersion(1, "分段 {{source_lang}}")],
      }),
      "POST /api/prompts/playground": () => ({
        stage: "segment",
        prompt: { id: "segment-default", version: 1, sha256: "s1" },
        cues: 2,
        output: [
          { index: 1, start_ms: 0, end_ms: 1500, text: "第一段斷句" },
          { index: 2, start_ms: 1500, end_ms: 3000, text: "第二段斷句" },
        ],
        validation: { passed: true, errors: [] },
        usage: { input_tokens: 50, output_tokens: 20 },
        estimate_usd: null,
      }),
    });
    await openEditor("segment-default");
    const panel = await fillRun();
    expect(panel.queryByLabelText("目標語言（選填）")).toBeNull();
    await userEvent.click(panel.getByRole("button", { name: "試跑" }));
    expect(await panel.findByText("驗證通過：2 句")).toBeTruthy();
    expect(panel.getByText("第一段斷句")).toBeTruthy();
    expect(panel.queryByText((_, el) => el?.tagName === "DEL")).toBeNull();
    expect(JSON.parse(String(api.calls("POST", "/api/prompts/playground")[0]!.init.body))).toEqual({
      prompt: "segment-default@1",
      item: "item-1",
      from: "06:00",
      to: "08:00",
      provider: "anthropic",
      model: "m1",
    });
  });

  it("試跑：translate 與 proofread 顯示選填目標語言並安全呈現 reflection", async () => {
    const api = promptsApi({
      "GET /api/prompts": () => ({
        prompts: [promptSummary("proofread-default", { builtin: true, kind: "proofread" }), mine],
      }),
      "GET /api/prompts/{id}/versions": () => ({
        id: "proofread-default",
        versions: [promptVersion(1, "校對 {{source_lang}} -> {{target_lang}}")],
      }),
      "POST /api/prompts/playground": () => ({
        stage: "proofread",
        prompt: { id: "proofread-default", version: 1, sha256: "p1" },
        cues: 1,
        output: [
          {
            index: 1,
            start_ms: 385000,
            end_ms: 388000,
            text: "這是更口語的繁體譯文",
            original: "這是初譯",
            reflection: "<script>alert(1)</script> 修正翻譯腔",
          },
        ],
        validation: { passed: true, errors: [] },
        usage: { input_tokens: 90, output_tokens: 45 },
        estimate_usd: null,
      }),
    });
    await openEditor("proofread-default");
    const panel = await fillRun();
    const targetInput = panel.getByLabelText("目標語言（選填）");
    expect(targetInput).toBeTruthy();
    // target_lang 選填：不填也能送出；填入後應帶進請求
    expect((panel.getByRole("button", { name: "試跑" }) as HTMLButtonElement).disabled).toBe(false);
    fireEvent.change(targetInput, { target: { value: "zh-Hant-TW" } });
    await userEvent.click(panel.getByRole("button", { name: "試跑" }));
    expect(await panel.findByText("驗證通過：1 句")).toBeTruthy();
    expect(panel.getByText(/校對理由：<script>alert\(1\)<\/script> 修正翻譯腔/)).toBeTruthy();
    expect(document.querySelector("script")).toBeNull();
    expect(JSON.parse(String(api.calls("POST", "/api/prompts/playground")[0]!.init.body))).toEqual({
      prompt: "proofread-default@1",
      item: "item-1",
      from: "06:00",
      to: "08:00",
      provider: "anthropic",
      model: "m1",
      target_lang: "zh-Hant-TW",
    });
  });

  it("試跑：不支援試跑的類型（chapters）顯示提示且比較版本隱藏輸出比較", async () => {
    promptsApi({
      "GET /api/prompts/{id}/versions": () => ({
        id: "my-chapters",
        versions: [promptVersion(1, "v1"), promptVersion(2, "v2")],
      }),
    });
    await openEditor("my-chapters");
    const panel = within(screen.getByRole("heading", { name: "試跑" }).closest("section")!);
    expect(panel.getByText(/這個類型的 prompt 不支援試跑/)).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "比較版本" }));
    const dialog = await screen.findByRole("dialog", { name: "比較 my-chapters 的版本" });
    expect(within(dialog).queryByText("也用同一段字幕試跑兩個版本")).toBeNull();
  });

  it("比較版本：顯示逐行差異", async () => {
    const api = promptsApi({
      "POST /api/prompts/{id}/compare": () => ({
        a: 1,
        b: 2,
        body_diff: [
          { op: "delete", text: "校對 {{title}}" },
          { op: "insert", text: "只修正錯字。{{glossary}}" },
        ],
      }),
    });
    await openEditor();
    await userEvent.click(screen.getByRole("button", { name: "比較版本" }));
    const dialog = await screen.findByRole("dialog", { name: "比較 my-correct 的版本" });
    await userEvent.click(within(dialog).getByRole("button", { name: "比較" }));
    const diff = await within(dialog).findByRole("list", { name: "內容的逐行差異" });
    expect(within(diff).getAllByRole("listitem")).toHaveLength(2);
    expect(within(diff).getByText("新增：")).toBeTruthy();
    expect(
      JSON.parse(String(api.calls("POST", "/api/prompts/my-correct/compare")[0]!.init.body)),
    ).toEqual({
      a: 1,
      b: 2,
    });
  });

  it("比較版本：segment 輸出句數不同時依時間對齊並完整顯示兩邊所有句子", async () => {
    promptsApi({
      "GET /api/prompts": () => ({
        prompts: [
          promptSummary("my-segment", { kind: "segment", default_version: 2, latest_version: 2 }),
        ],
      }),
      "GET /api/prompts/{id}/versions": () => ({
        id: "my-segment",
        versions: [promptVersion(1, "合併"), promptVersion(2, "切分")],
      }),
      "POST /api/prompts/{id}/compare": () => ({
        a: 1,
        b: 2,
        body_diff: [
          { op: "delete", text: "合併" },
          { op: "insert", text: "切分" },
        ],
        outputs: {
          a: {
            stage: "segment",
            prompt: { id: "my-segment", version: 1, sha256: "a1" },
            cues: 3,
            output: [{ index: 1, start_ms: 0, end_ms: 4000, text: "整句合併輸出" }],
            validation: { passed: true, errors: [] },
            usage: { input_tokens: 40, output_tokens: 20 },
            estimate_usd: null,
          },
          b: {
            stage: "segment",
            prompt: { id: "my-segment", version: 2, sha256: "b2" },
            cues: 3,
            output: [
              { index: 1, start_ms: 0, end_ms: 1500, text: "切分第一句" },
              { index: 2, start_ms: 1500, end_ms: 2500, text: "切分第二句" },
              { index: 3, start_ms: 2500, end_ms: 4000, text: "切分第三句" },
            ],
            validation: { passed: true, errors: [] },
            usage: { input_tokens: 40, output_tokens: 25 },
            estimate_usd: null,
          },
        },
      }),
    });
    await openEditor("my-segment");
    await userEvent.click(screen.getByRole("button", { name: "比較版本" }));
    const dialog = await screen.findByRole("dialog", { name: "比較 my-segment 的版本" });
    await userEvent.click(within(dialog).getByLabelText("也用同一段字幕試跑兩個版本"));
    await screen.findByRole("option", { name: "第一部" });
    await userEvent.selectOptions(within(dialog).getByLabelText("影音"), "item-1");
    fireEvent.change(within(dialog).getByLabelText("範圍開始"), { target: { value: "00:00" } });
    fireEvent.change(within(dialog).getByLabelText("範圍結束"), { target: { value: "00:10" } });
    fireEvent.change(within(dialog).getByLabelText("Provider"), { target: { value: "anthropic" } });
    fireEvent.change(within(dialog).getByLabelText("模型"), { target: { value: "m1" } });
    await userEvent.click(within(dialog).getByRole("button", { name: "比較" }));
    expect(await within(dialog).findByText("整句合併輸出")).toBeTruthy();
    expect(within(dialog).getByText("切分第一句")).toBeTruthy();
    expect(within(dialog).getByText("切分第二句")).toBeTruthy();
    expect(within(dialog).getByText("切分第三句")).toBeTruthy();
  });

  it("試跑與比較版本依 provider 填入模型建議並保留自訂輸入", async () => {
    promptsApi({
      "GET /api/providers/{id}/models": (req) => ({
        provider: req.params.id,
        kind: "llm",
        models: [{ id: "claude-sonnet-4-20250514", display_name: "Claude Sonnet 4" }],
        cached: false,
      }),
    });
    await openEditor();
    const panel = within(screen.getByRole("heading", { name: "試跑" }).closest("section")!);
    fireEvent.change(panel.getByLabelText("Provider"), { target: { value: "anthropic" } });
    const modelInput = panel.getByLabelText("模型") as HTMLInputElement;
    const listId = modelInput.getAttribute("list");
    expect(listId).toBeTruthy();
    await waitFor(() => {
      const opts = [...document.getElementById(listId!)!.querySelectorAll("option")];
      expect(opts.map((o) => o.value)).toEqual(["claude-sonnet-4-20250514"]);
    });

    // 比較版本的試跑表單也同步帶入相同建議。
    await userEvent.click(screen.getByRole("button", { name: "比較版本" }));
    const dialog = await screen.findByRole("dialog", { name: "比較 my-correct 的版本" });
    await userEvent.click(within(dialog).getByLabelText("也用同一段字幕試跑兩個版本"));
    const cmpModel = within(dialog).getByLabelText("模型") as HTMLInputElement;
    const cmpListId = cmpModel.getAttribute("list");
    expect(cmpListId).toBeTruthy();
    await waitFor(() => {
      const opts = [...document.getElementById(cmpListId!)!.querySelectorAll("option")];
      expect(opts.map((o) => o.value)).toEqual(["claude-sonnet-4-20250514"]);
    });
    fireEvent.change(cmpModel, { target: { value: "my-custom-model" } });
    expect(cmpModel.value).toBe("my-custom-model");
  });
});
