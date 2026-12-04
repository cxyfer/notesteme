import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode, useState, type ReactNode } from "react";
import { describe, expect, it, vi } from "vitest";

import { expectNoA11yViolations } from "../test/axe";
import { item } from "../test/fixtures";
import { apiError, mockApi } from "../test/mockApi";
import { renderRoute, signIn } from "../test/render";
import { style } from "../test/tuneFixtures";
import { AssStylePreview } from "./AssStylePreview";
import { AssStylePreviewModal } from "./AssStylePreviewModal";

function pngResponse(
  source: "frame" | "canvas" = "canvas",
  captions: "item" | "sample" = "sample",
) {
  return new Response(new Blob(["png"], { type: "image/png" }), {
    status: 200,
    headers: {
      "Content-Type": "image/png",
      "X-Notesteme-Preview-Source": source,
      "X-Notesteme-Preview-Captions": captions,
    },
  });
}

function wrap(ui: ReactNode, strict = false) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const inner = <QueryClientProvider client={qc}>{ui}</QueryClientProvider>;
  return render(strict ? <StrictMode>{inner}</StrictMode> : inner);
}

describe("AssStylePreview 共用預覽元件", () => {
  it("無影片時立即送出範例畫布預覽（零延遲），並在 A→B→A 晚到回應時丟棄過期結果", async () => {
    const resolvers: Array<() => void> = [];
    const api = mockApi({
      "POST /api/ass-styles/preview": () =>
        new Promise<Response>((resolve) => {
          resolvers.push(() => resolve(pngResponse("canvas", "sample")));
        }),
    });

    const { rerender } = wrap(<AssStylePreview style="default" />);
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1));
    // 第一次先完成建立 hasSettled=true
    await act(async () => resolvers.shift()!());
    const img1 = await screen.findByRole("img", { name: "樣式 default 的範例畫布預覽" });
    const firstUrl = img1.getAttribute("src")!;

    // 切到 light（發起 B），再切回 dark（發起 C）
    await userEvent.click(screen.getByRole("button", { name: "淺色" }));
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(2));
    await userEvent.click(screen.getByRole("button", { name: "深色" }));
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(3));

    const resolveB = resolvers.shift()!;
    const resolveC = resolvers.shift()!;
    // 先完成 C，再晚到完成 B
    await act(async () => resolveC());
    await waitFor(() => expect(screen.getByRole("img").getAttribute("src")).not.toBe(firstUrl));
    const urlC = screen.getByRole("img").getAttribute("src")!;

    await act(async () => resolveB());
    // 晚到的 B 不得蓋過 C，也不得建立新的 Object URL
    expect(screen.getByRole("img").getAttribute("src")).toBe(urlC);
    expect(URL.createObjectURL).toHaveBeenCalledTimes(2);
    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <AssStylePreview style="default" disabled />
      </QueryClientProvider>,
    );
    // disabled 時保留既有預覽圖、不再送出新請求
    expect(screen.getByRole("img").getAttribute("src")).toBe(urlC);
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(3);
  });

  it("Object URL 回收：僅在 DOM 不再引用舊 URL 後撤銷，且每個 URL 恰好回收一次（含 StrictMode）", async () => {
    const revokedWhileInDom: string[] = [];
    const revokedList: string[] = [];
    let counter = 0;
    URL.createObjectURL = vi.fn(() => `blob:seq-${++counter}`);
    URL.revokeObjectURL = vi.fn((u: string) => {
      revokedList.push(u);
      const img = document.querySelector("img.style-preview__img");
      if (img?.getAttribute("src") === u) {
        revokedWhileInDom.push(u);
      }
    });

    mockApi({
      "POST /api/ass-styles/preview": () => pngResponse("canvas", "sample"),
    });

    const { unmount } = wrap(<AssStylePreview style="default" />, true);
    const img1 = await screen.findByRole("img", { name: "樣式 default 的範例畫布預覽" });
    const url1 = img1.getAttribute("src")!;

    await userEvent.click(screen.getByRole("button", { name: "淺色" }));
    await waitFor(() => expect(screen.getByRole("img").getAttribute("src")).not.toBe(url1));
    const url2 = screen.getByRole("img").getAttribute("src")!;

    // url1 已被撤銷，且撤銷當下 DOM 已切到 url2
    expect(revokedWhileInDom).toEqual([]);
    expect(revokedList.filter((u) => u === url1)).toHaveLength(1);
    expect(revokedList.includes(url2)).toBe(false);

    unmount();
    expect(revokedList.filter((u) => u === url2)).toHaveLength(1);
    expect(revokedList.filter((u) => u === url1)).toHaveLength(1);
  });

  it("未 commit 被取代或卸載時仍能精準回收每一個 Object URL（零洩漏）", async () => {
    const revoked: string[] = [];
    let counter = 0;
    URL.createObjectURL = vi.fn(() => `blob:uncommitted-${++counter}`);
    URL.revokeObjectURL = vi.fn((u: string) => {
      revoked.push(u);
    });

    let resolveReq: ((r: Response) => void) | undefined;
    mockApi({
      "POST /api/ass-styles/preview": () =>
        new Promise<Response>((resolve) => {
          resolveReq = resolve;
        }),
    });

    const { unmount } = wrap(<AssStylePreview style="default" />);
    await waitFor(() => expect(resolveReq).toBeDefined());
    // 模擬已 resolve 並建立 URL 後立刻卸載
    await act(async () => {
      resolveReq!(pngResponse());
      await Promise.resolve();
      unmount();
    });
    const createdCount = (URL.createObjectURL as ReturnType<typeof vi.fn>).mock.calls.length;
    expect(revoked).toHaveLength(createdCount);
    expect(new Set(revoked).size).toBe(createdCount);
  });

  it("501/502 降級：ErrorCallout 在框外顯示後端訊息（無 yt-dlp），框內渲染近似預覽且精準區分自動 vs 明填字型", async () => {
    mockApi({
      "POST /api/ass-styles/preview": () =>
        apiError(
          502,
          "upstream_failed",
          "ffmpeg 渲染預覽失敗，請確認 ffmpeg 含 libass（可執行 notesteme doctor）。",
        ),
    });

    // primary 明填 "Noto Sans"（primary_font_auto=false），translation 自動字型（translation_font_auto=true）
    const st = style("custom-mix", {
      primary_font_auto: false,
      translation_font_auto: true,
    });
    const { container } = wrap(
      <AssStylePreview style="custom-mix" styleData={st} showLangControls={true} />,
    );

    const alert = await screen.findByText(/ffmpeg 含 libass/);
    // ErrorCallout 位於 .style-preview__frame 外部
    const frame = container.querySelector(".style-preview__frame")!;
    expect(frame.contains(alert)).toBe(false);
    expect(frame.classList.contains("style-preview__frame--approx")).toBe(true);
    expect(container.textContent).not.toMatch(/yt-dlp/);

    // 框內沒有 <img>，且有近似預覽標示與 region
    expect(within(frame as HTMLElement).queryByRole("img")).toBeNull();
    expect(screen.getByText("瀏覽器近似預覽（伺服器無法渲染）")).toBeTruthy();
    expect(
      within(frame as HTMLElement).getByRole("region", {
        name: "樣式 custom-mix 的瀏覽器近似預覽",
      }),
    ).toBeTruthy();

    // 切換語言至 ja：自動字型的 translation 改為 Noto Sans CJK JP，明填字型的 primary 維持 Noto Sans
    await userEvent.selectOptions(screen.getByLabelText("目標語言"), "ja");
    await userEvent.selectOptions(screen.getByLabelText("原文語言"), "ja");
    const transEl = frame.querySelector('[data-approx-line="translation"]')!;
    const primEl = frame.querySelector('[data-approx-line="primary"]')!;
    expect(transEl.getAttribute("data-approx-font")).toBe("Noto Sans CJK JP");
    expect(primEl.getAttribute("data-approx-font")).toBe("Noto Sans");
  });

  it("403 權限不足時清除既有圖片、顯示後端訊息且不顯示近似預覽", async () => {
    let deny = false;
    mockApi({
      "POST /api/ass-styles/preview": () =>
        deny ? apiError(403, "forbidden", "權限不足：需要 read scope。") : pngResponse(),
    });
    const st = style("default", {
      builtin: true,
      primary_font_auto: true,
      translation_font_auto: true,
    });
    const { container } = wrap(<AssStylePreview style="default" styleData={st} />);
    expect(await screen.findByRole("img")).toBeTruthy();

    deny = true;
    await userEvent.click(screen.getByRole("button", { name: "淺色" }));
    expect(await screen.findByText(/需要 read scope/)).toBeTruthy();
    expect(screen.queryByRole("img")).toBeNull();
    expect(container.querySelector('[data-approx-preview="true"]')).toBeNull();
  });

  it("media → sample → media 切換不將 sampleDefaultLang 污染進媒體請求", async () => {
    const api = mockApi({
      "GET /api/items": () => ({ items: [item(1, { id: "item-1", title: "示範影片" })], total: 1 }),
      "POST /api/ass-styles/preview": (req) => {
        const b = req.body as { item?: string };
        return pngResponse(b.item ? "frame" : "canvas", b.item ? "item" : "sample");
      },
    });

    wrap(
      <AssStylePreview
        style="default"
        showLangControls={true}
        initialState={{ sourceMode: "media", item: "item-1", at: "00:15", lang: "" }}
        sampleDefaultLang="zh-Hant"
        sampleDefaultSourceLang="en"
      />,
    );

    // 1) 初始媒體模式：省略 lang 與 source_lang，沿用與下載一致的預設選軌
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1));
    const body1 = JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[0]!.init.body));
    expect(body1).toEqual({ style: "default", item: "item-1", at: "00:15" });

    // 2) 切換至範例畫布：套用 sampleDefaultLang / sampleDefaultSourceLang
    await userEvent.click(screen.getByRole("button", { name: "範例畫布" }));
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(2));
    const body2 = JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[1]!.init.body));
    expect(body2).toEqual({ style: "default", lang: "zh-Hant", source_lang: "en" });

    // 3) 切回媒體影格（未手動覆寫語言）：不得將 zh-Hant 帶入媒體請求
    await userEvent.click(screen.getByRole("button", { name: "媒體影格" }));
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(3));
    const body3 = JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[2]!.init.body));
    expect(body3).toEqual({ style: "default", item: "item-1", at: "00:15" });
    expect(body3.lang).toBeUndefined();
    expect(body3.source_lang).toBeUndefined();
  });

  it("自訂範例文字：Unicode 碼點與行數驗證，並保護 IME 組字不提早送出", async () => {
    const api = mockApi({
      "POST /api/ass-styles/preview": () => pngResponse(),
    });
    wrap(<AssStylePreview style="default" />);
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1));

    await userEvent.click(screen.getByText("自訂範例文字"));
    const transBox = screen.getByLabelText("譯文範例");

    // IME 組字期間不觸發新請求
    fireEvent.compositionStart(transBox);
    fireEvent.change(transBox, { target: { value: "ㄋㄧˇ" } });
    await new Promise((r) => setTimeout(r, 380));
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1);

    fireEvent.change(transBox, { target: { value: "你好" } });
    fireEvent.compositionEnd(transBox);
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(2));
    const sent = JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[1]!.init.body));
    expect(sent.sample_text).toEqual({ translation: "你好" });

    // 200 個 emoji（400 UTF-16 code units 但僅 200 Unicode runes）應為合法
    const ok200 = "😀".repeat(200);
    fireEvent.change(transBox, { target: { value: ok200 } });
    expect(screen.queryByRole("alert")).toBeNull();

    // 201 個 emoji 超限應立即顯示錯誤並暫停送出
    fireEvent.change(transBox, { target: { value: "😀".repeat(201) } });
    expect(await screen.findByText("範例文字最多 200 個字元、3 行。")).toBeTruthy();

    // 4 行亦超限
    fireEvent.change(transBox, { target: { value: "1\n2\n3\n4" } });
    expect(screen.getByText("範例文字最多 200 個字元、3 行。")).toBeTruthy();
  });

  it("AssStylePreviewModal：支援 Esc 關閉、焦點還原與 portal axe 無違規", async () => {
    mockApi({
      "POST /api/ass-styles/preview": () => pngResponse(),
      "GET /api/ass-styles": () => ({
        styles: [
          style("default", { builtin: true, primary_font_auto: true, translation_font_auto: true }),
          style("large", { builtin: true, primary_font_auto: true, translation_font_auto: true }),
        ],
      }),
    });
    signIn();
    // 透過 router 環境驗證 Link 與 Modal portal axe
    const { container } = renderRoute("/styles");
    const openBtns = await screen.findAllByRole("button", { name: "預覽" });
    const trigger = openBtns[0]!;
    await userEvent.click(trigger);

    const dialog = await screen.findByRole("dialog", { name: "樣式預覽：default" });
    expect(await within(dialog).findByRole("img")).toBeTruthy();
    await expectNoA11yViolations(dialog);
    await expectNoA11yViolations(document.body);

    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    expect(document.activeElement).toBe(trigger);
    expect(container).toBeTruthy();
  });

  it("AssStylePreviewModal 切換樣式時忽略外部 patch 與 disabled", async () => {
    const api = mockApi({
      "POST /api/ass-styles/preview": () => pngResponse(),
    });
    const list = [
      style("default", { builtin: true, primary_font_auto: true, translation_font_auto: true }),
      style("large", { builtin: true, primary_font_auto: true, translation_font_auto: true }),
    ];
    function Harness() {
      const [open, setOpen] = useState(true);
      return (
        <AssStylePreviewModal
          open={open}
          onOpenChange={setOpen}
          style="default"
          styles={list}
          patch={{ primary: { size: 70 } }}
          disabled={true}
          showEditLink={false}
        />
      );
    }
    wrap(<Harness />);
    // 初始為 default 且 disabled=true -> 尚未送出預覽
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(0);
    // 切換為 large -> 應解除 disabled 並省略 patch 送出預覽
    await userEvent.selectOptions(screen.getByLabelText("預覽樣式"), "large");
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1));
    const body = JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[0]!.init.body));
    expect(body).toEqual({ style: "large" });
  });
});
