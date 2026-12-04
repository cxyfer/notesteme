import { act, fireEvent, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { expectNoA11yViolations } from "../../test/axe";
import { item } from "../../test/fixtures";
import { apiError, mockApi } from "../../test/mockApi";
import { expectHeaderAction } from "../../test/pageHead";
import { renderRoute, signIn } from "../../test/render";
import { style } from "../../test/tuneFixtures";
import { compactPatch, validatePatch } from "./styleModel";

const builtin = style("default", {
  builtin: true,
  primary_font_auto: true,
  translation_font_auto: true,
});
const custom = style("mine", {
  primary_font_auto: true,
  translation_font_auto: true,
});

const png = (source: "frame" | "canvas" = "canvas", captions: "item" | "sample" = "sample") =>
  new Response(new Blob(["png"], { type: "image/png" }), {
    status: 200,
    headers: {
      "Content-Type": "image/png",
      "X-Notesteme-Preview-Source": source,
      "X-Notesteme-Preview-Captions": captions,
    },
  });

function stylesApi(extra: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    "GET /api/ass-styles": () => ({
      styles: [
        builtin,
        style("large", { builtin: true, primary_font_auto: true, translation_font_auto: true }),
        custom,
      ],
    }),
    "GET /api/ass-styles/{id}": (req) =>
      [builtin, custom].find((s) => s.id === req.params.id) ??
      apiError(404, "not_found", "找不到這個樣式。"),
    "GET /api/items": () => ({ items: [item(1, { id: "item-1", title: "第一部" })], total: 1 }),
    "POST /api/ass-styles/preview": () => png(),
    ...extra,
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("字幕樣式：模型", () => {
  it("只保留改過的欄位；顏色與範圍先在前端檢查", () => {
    expect(compactPatch({ primary: {}, layout: {} })).toBeUndefined();
    expect(compactPatch({ primary: { size: 60 }, translation: {} })).toEqual({
      primary: { size: 60 },
    });
    expect(
      validatePatch({
        primary: { color: "#FFF", size: 0 },
        translation: { outline_color: "#00000080", shadow: 51 },
        layout: { margin_v: 2000 },
      }),
    ).toEqual({
      "primary.color": "color",
      "primary.size": "range",
      "translation.shadow": "range",
      "layout.margin_v": "range",
    });
  });
});

// IntersectionObserver 的替身：測試決定哪些縮圖進入視窗
class FakeIO {
  static all: FakeIO[] = [];
  els: Element[] = [];
  constructor(private cb: IntersectionObserverCallback) {
    FakeIO.all.push(this);
  }
  observe(el: Element) {
    this.els.push(el);
  }
  disconnect() {
    this.els = [];
  }
  unobserve() {}
  takeRecords() {
    return [];
  }
  static show(el: Element) {
    for (const io of FakeIO.all.filter((x) => x.els.includes(el)))
      io.cb(
        [{ isIntersecting: true, target: el } as unknown as IntersectionObserverEntry],
        io as unknown as IntersectionObserver,
      );
  }
}

describe("字幕樣式：內建樣式比較（pages.md §9）", () => {
  beforeEach(() => {
    FakeIO.all = [];
    vi.stubGlobal("IntersectionObserver", FakeIO);
  });

  it("預設於範例畫布比較，進入視窗才送出且一次一張；切換背景與影音皆重送，點擊縮圖開放大彈窗（axe 無違規）", async () => {
    const pending: (() => void)[] = [];
    const api = stylesApi({
      "POST /api/ass-styles/preview": () =>
        new Promise<Response>((resolve) => pending.push(() => resolve(png()))),
    });
    signIn();
    const { container } = renderRoute("/styles");
    const section = await screen.findByRole("region", { name: "內建樣式比較" });
    const cells = within(section).getAllByRole("listitem");
    expect(cells.map((c) => within(c).getByRole("figure").textContent)).toEqual([
      expect.stringContaining("default"),
      expect.stringContaining("large"),
    ]);
    // 還沒進入視窗：不送任何預覽
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(0);
    act(() => {
      FakeIO.show(cells[0]!);
      FakeIO.show(cells[1]!);
    });
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1));
    expect(JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[0]!.init.body))).toEqual({
      style: "default",
    });
    // 前一張完成才送下一張
    await act(async () => pending.shift()!());
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(2));
    expect(
      JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[1]!.init.body)).style,
    ).toBe("large");
    await act(async () => pending.shift()!());
    expect(await within(section).findByRole("img", { name: "「large」樣式的預覽" })).toBeTruthy();
    expect(within(section).getByRole("img", { name: "「default」樣式的預覽" })).toBeTruthy();
    await expectNoA11yViolations(container);

    // 切換背景亮度：重送帶 background: "contrast"
    await userEvent.selectOptions(within(section).getByLabelText("背景亮度"), "contrast");
    const cellsAfterBg = within(section).getAllByRole("listitem");
    act(() => FakeIO.show(cellsAfterBg[0]!));
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(3));
    expect(JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[2]!.init.body))).toEqual({
      style: "default",
      background: "contrast",
    });
    await act(async () => pending.shift()!());

    // 點擊縮圖按鈕開啟放大預覽彈窗並保留目前背景設定
    await userEvent.click(within(section).getByRole("button", { name: /放大預覽「default」樣式/ }));
    const dialog = await screen.findByRole("dialog", { name: "樣式預覽：default" });
    expect(
      within(dialog).getByRole("button", { name: "明暗對照" }).getAttribute("aria-pressed"),
    ).toBe("true");
  });

  it("502 失敗縮圖顯示後端原因（不含 yt-dlp），不擋下一張", async () => {
    stylesApi({
      "POST /api/ass-styles/preview": (req) =>
        (req.body as { style: string }).style === "default"
          ? apiError(502, "upstream_failed", "ffmpeg 渲染預覽失敗，請確認 ffmpeg 含 libass。")
          : png(),
    });
    vi.stubGlobal("IntersectionObserver", undefined);
    signIn();
    renderRoute("/styles");
    const section = await screen.findByRole("region", { name: "內建樣式比較" });
    expect(await within(section).findByRole("img", { name: "「large」樣式的預覽" })).toBeTruthy();
    expect(within(section).getByText(/請確認 ffmpeg 含 libass/)).toBeTruthy();
    expect(section.textContent).not.toMatch(/yt-dlp/);
  });

  it("首張遇到 403 時立即停止同批其餘縮圖排程並顯示區塊錯誤", async () => {
    const api = stylesApi({
      "POST /api/ass-styles/preview": () =>
        apiError(403, "forbidden", "權限不足：需要 read scope。"),
    });
    vi.stubGlobal("IntersectionObserver", undefined);
    signIn();
    renderRoute("/styles");
    const section = await screen.findByRole("region", { name: "內建樣式比較" });
    expect(await within(section).findByText(/需要 read scope/)).toBeTruthy();
    // 僅發送首張 default，不應繼續送 large
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1);
  });

  it("StrictMode 的模擬卸載後仍會送出第一張", async () => {
    vi.stubGlobal("IntersectionObserver", undefined);
    const api = stylesApi({ "POST /api/ass-styles/preview": () => png() });
    const { BuiltinCompare } = await import("./BuiltinCompare");
    const { render } = await import("@testing-library/react");
    const { QueryClient, QueryClientProvider } = await import("@tanstack/react-query");
    const { StrictMode } = await import("react");
    render(
      <StrictMode>
        <QueryClientProvider client={new QueryClient()}>
          <BuiltinCompare styles={["default", "large"]} />
        </QueryClientProvider>
      </StrictMode>,
    );
    expect(await screen.findByRole("img", { name: "「large」樣式的預覽" })).toBeTruthy();
    expect(screen.getByRole("img", { name: "「default」樣式的預覽" })).toBeTruthy();
    expect(api.calls("POST", "/api/ass-styles/preview").length).toBeGreaterThanOrEqual(2);
  });

  it("媒體庫沒有影音時仍於範例畫布顯示比較格，並隱藏影音選擇器", async () => {
    vi.stubGlobal("IntersectionObserver", undefined);
    stylesApi({ "GET /api/items": () => ({ items: [], total: 0 }) });
    signIn();
    renderRoute("/styles");
    const section = await screen.findByRole("region", { name: "內建樣式比較" });
    expect(await within(section).findByRole("img", { name: "「default」樣式的預覽" })).toBeTruthy();
    expect(within(section).queryByLabelText("影音")).toBeNull();
  });
});

describe("字幕樣式：列表", () => {
  it("內建在前、自訂在後；每列皆可開預覽彈窗並複製成自訂樣式（axe 無違規）", async () => {
    const api = stylesApi({
      "POST /api/ass-styles": (req) => {
        expect(req.body).toEqual({ from: "default", name: "default-custom" });
        return new Response(JSON.stringify(style("default-custom")), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      },
    });
    signIn();
    const { container, router } = renderRoute("/styles");
    await screen.findByRole("heading", { level: 1, name: "字幕樣式" });
    const builtinList = within(
      (await screen.findByRole("heading", { name: "內建樣式" })).closest("section")!,
    );
    expect(builtinList.getAllByRole("listitem")).toHaveLength(2);
    const customList = within(
      screen.getByRole("heading", { name: "自訂樣式" }).closest("section")!,
    );
    expect(customList.getByRole("link", { name: "mine" })).toBeTruthy();
    await expectNoA11yViolations(container);

    // 自訂樣式列「預覽」開啟彈窗
    await userEvent.click(customList.getByRole("button", { name: "預覽" }));
    const previewDlg = await screen.findByRole("dialog", { name: "樣式預覽：mine" });
    expect(await within(previewDlg).findByRole("img")).toBeTruthy();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    await userEvent.click(builtinList.getAllByRole("button", { name: "複製成自訂樣式" })[0]!);
    const dialog = await screen.findByRole("dialog", { name: "複製 default" });
    await userEvent.click(within(dialog).getByRole("button", { name: "建立自訂樣式" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/styles/default-custom"));
    expect(api.calls("POST", "/api/ass-styles")).toHaveLength(1);
    expect(await screen.findByText("已建立 default-custom")).toBeTruthy();
  });

  it("匯入 .ass：讀取檔案內容送出", async () => {
    const api = stylesApi({
      "POST /api/ass-styles/import": (req) => {
        expect(req.body).toMatchObject({ name: "anime", content: "[V4+ Styles]\nStyle: Default" });
        return new Response(JSON.stringify(style("anime")), {
          status: 201,
          headers: { "Content-Type": "application/json" },
        });
      },
    });
    signIn();
    const { router } = renderRoute("/styles");
    await expectHeaderAction("匯入 .ass 樣式");
    await userEvent.click(await screen.findByRole("button", { name: "匯入 .ass 樣式" }));
    const dialog = await screen.findByRole("dialog", { name: "匯入 .ass 樣式" });
    const file = new File(["[V4+ Styles]\nStyle: Default"], "Anime.ass", { type: "text/plain" });
    await userEvent.upload(within(dialog).getByLabelText(".ass／.ssa 檔"), file);
    expect((within(dialog).getByLabelText("名稱") as HTMLInputElement).value).toBe("anime");
    await userEvent.click(within(dialog).getByRole("button", { name: "匯入" }));
    await waitFor(() => expect(router.state.location.pathname).toBe("/styles/anime"));
    expect(api.calls("POST", "/api/ass-styles/import")).toHaveLength(1);
  });
});

describe("字幕樣式：編輯", () => {
  it("內建樣式唯讀且自動呈現即時範例預覽，只能複製（axe 無違規）", async () => {
    stylesApi();
    signIn();
    const { container } = renderRoute("/styles/default");
    await screen.findByRole("heading", { level: 1, name: "default" });
    expect(await screen.findByRole("img", { name: "樣式 default 的範例畫布預覽" })).toBeTruthy();
    expect(await screen.findByRole("button", { name: "複製成自訂樣式" })).toBeTruthy();
    // 欄位在 disabled 的 fieldset 裡
    expect(screen.getByLabelText("大小").matches(":disabled")).toBe(true);
    expect(screen.queryByRole("button", { name: "儲存變更" })).toBeNull();
    await expectNoA11yViolations(container);
  });

  it("自動字型改為明填同名字型（Noto Sans）時保留於 patch 與預覽請求", async () => {
    const api = stylesApi({
      "PATCH /api/ass-styles/{id}": (req) => ({ ...custom, ...(req.body as object) }),
    });
    signIn();
    renderRoute("/styles/mine");
    const fontInput = (await screen.findByLabelText("字型")) as HTMLInputElement;
    // primary_font_auto=true 時輸入框為空、placeholder 顯示自動字型
    expect(fontInput.value).toBe("");
    expect(fontInput.placeholder).toBe("Noto Sans");
    fireEvent.change(fontInput, { target: { value: "Noto Sans" } });
    const save = screen.getByRole("button", { name: "儲存變更" }) as HTMLButtonElement;
    expect(save.disabled).toBe(false);

    await userEvent.click(save);
    await waitFor(() => expect(api.calls("PATCH", "/api/ass-styles/mine")).toHaveLength(1));
    const body = JSON.parse(String(api.calls("PATCH", "/api/ass-styles/mine")[0]!.init.body));
    expect(body).toEqual({ primary: { font: "Noto Sans" } });
  });

  it("儲存只送改過的欄位；分頁可以用方向鍵切換", async () => {
    const api = stylesApi({
      "PATCH /api/ass-styles/{id}": (req) => ({ ...custom, ...(req.body as object) }),
    });
    signIn();
    renderRoute("/styles/mine");
    const size = (await screen.findByLabelText("大小")) as HTMLInputElement;
    const save = screen.getByRole("button", { name: "儲存變更" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    fireEvent.change(size, { target: { value: "60" } });
    // 顏色格式錯誤時不能儲存
    fireEvent.change(screen.getByLabelText("文字"), { target: { value: "#FFF" } });
    expect(await screen.findByText("格式是 #RRGGBB 或 #RRGGBBAA。")).toBeTruthy();
    expect(save.disabled).toBe(true);
    fireEvent.change(screen.getByLabelText("文字"), { target: { value: "#FFFFFF80" } });

    const tab = screen.getByRole("tab", { name: "原文行" });
    tab.focus();
    await userEvent.keyboard("{ArrowRight}{ArrowRight}");
    expect(screen.getByRole("tab", { name: "版面" }).getAttribute("aria-selected")).toBe("true");
    await userEvent.selectOptions(screen.getByLabelText("位置"), "8");

    await userEvent.click(save);
    await waitFor(() => expect(api.calls("PATCH", "/api/ass-styles/mine")).toHaveLength(1));
    const body = JSON.parse(String(api.calls("PATCH", "/api/ass-styles/mine")[0]!.init.body));
    expect(body).toEqual({
      primary: { size: 60, color: "#FFFFFF80" },
      layout: { alignment: 8 },
    });
    expect(await screen.findByText("已儲存")).toBeTruthy();
  });

  it("預覽：預設即渲染範例畫布，連續修改防抖只送最後一次，可切媒體影格與放大預覽，502 顯示近似預覽與原因", async () => {
    let fail = false;
    const api = stylesApi({
      "POST /api/ass-styles/preview": (req) => {
        if (fail) {
          return apiError(502, "upstream_failed", "ffmpeg 渲染預覽失敗，請確認 ffmpeg 含 libass。");
        }
        const b = req.body as { item?: string };
        return png(b.item ? "frame" : "canvas", b.item ? "item" : "sample");
      },
    });
    signIn();
    renderRoute("/styles/mine");
    // 進入頁面不選影音即顯示範例畫布預覽
    expect(await screen.findByRole("img", { name: "樣式 mine 的範例畫布預覽" })).toBeTruthy();
    expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(1);

    // 連續修改大小，防抖只送最後一次（size: 63）
    const size = screen.getByLabelText("大小");
    fireEvent.change(size, { target: { value: "61" } });
    fireEvent.change(size, { target: { value: "62" } });
    fireEvent.change(size, { target: { value: "63" } });
    await waitFor(() => expect(api.calls("POST", "/api/ass-styles/preview")).toHaveLength(2));
    expect(
      JSON.parse(String(api.calls("POST", "/api/ass-styles/preview")[1]!.init.body)),
    ).toMatchObject({
      style: "mine",
      patch: { primary: { size: 63 } },
    });

    // 放大預覽彈窗鎖定目前草稿樣式（不顯示樣式切換選單）
    await userEvent.click(screen.getByRole("button", { name: "放大預覽" }));
    const modal = await screen.findByRole("dialog", { name: "樣式預覽：mine" });
    expect(within(modal).queryByLabelText("預覽樣式")).toBeNull();
    await userEvent.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

    // 切到媒體影格並選取影音
    await userEvent.click(screen.getByRole("button", { name: "媒體影格" }));
    await screen.findByRole("option", { name: "第一部" });
    await userEvent.selectOptions(screen.getByLabelText("影音"), "item-1");
    expect(await screen.findByRole("img", { name: /樣式 mine 在 00:00 的預覽畫面/ })).toBeTruthy();

    fail = true;
    fireEvent.change(screen.getByLabelText("畫面時間"), { target: { value: "06:25" } });
    expect(await screen.findByText(/請確認 ffmpeg 含 libass/)).toBeTruthy();
    expect(screen.getByText("瀏覽器近似預覽（伺服器無法渲染）")).toBeTruthy();
    expect(screen.queryByRole("img", { name: /預覽畫面/ })).toBeNull();
  });

  it("找不到樣式時顯示 404 頁", async () => {
    stylesApi();
    signIn();
    renderRoute("/styles/nope");
    expect(await screen.findByRole("heading", { level: 1, name: "找不到這個頁面" })).toBeTruthy();
  });
});
