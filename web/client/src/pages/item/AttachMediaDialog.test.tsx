import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";

import { expectNoA11yViolations } from "../../test/axe";
import { cue, detail, item, stage } from "../../test/fixtures";
import { apiError, mockApi, type MockHandler } from "../../test/mockApi";
import { renderRoute, signIn } from "../../test/render";

type Detail = ReturnType<typeof detail>;
type AttachedMedia = NonNullable<Detail["attached_media"]>;

function setupSubtitleItem(
  opts: {
    attached?: AttachedMedia | null;
    routes?: Record<string, MockHandler>;
  } = {},
) {
  let currentAttached: AttachedMedia | null = opts.attached ?? null;
  const makeDetail = (): Detail => ({
    ...detail(
      item(1, {
        id: "item-sub",
        platform: "subtitle",
        external_id: "sub:abc123",
        title: "純字幕筆記項目",
        original_lang: "zh-Hant",
      }),
      [
        stage("metadata", "done"),
        stage("transcript", "done", { executor: "subtitle" }),
        stage("normalize", "done"),
        stage("segment", "done"),
      ],
    ),
    attached_media: currentAttached,
  });

  const api = mockApi({
    "GET /api/items/{id}": (req) =>
      req.params.id === "item-sub" || req.params.id === "sub:abc123"
        ? makeDetail()
        : apiError(404, "not_found"),
    "GET /api/items/{id}/cues": () => ({
      variant: "segmented",
      lang: "zh-Hant",
      cues: [cue(1, 5, 8, "測試字幕句子")],
    }),
    "GET /api/items/{id}/runs": () => ({ runs: [] }),
    ...opts.routes,
  });

  return {
    api,
    setAttached: (next: AttachedMedia | null) => {
      currentAttached = next;
    },
  };
}

describe("純字幕補掛媒體與時間軸對齊", () => {
  it("純字幕未關聯時顯示提示與按鈕", async () => {
    setupSubtitleItem();
    signIn();
    renderRoute("/items/item-sub");

    expect(await screen.findByText(/尚未關聯影音媒體/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "關聯媒體／對齊時間軸…" })).toBeTruthy();
  });

  it("非純字幕項目不顯示補掛媒體按鈕", async () => {
    mockApi({
      "GET /api/items/{id}": () =>
        detail(
          item(2, {
            id: "item-yt",
            platform: "youtube",
            external_id: "abcdEFGhijk",
            title: "YouTube 影片",
          }),
          [stage("metadata", "done"), stage("transcript", "done")],
        ),
      "GET /api/items/{id}/cues": () => ({
        variant: "source",
        lang: "zh-Hant",
        cues: [cue(1, 0, 2, "Hi")],
      }),
      "GET /api/items/{id}/runs": () => ({ runs: [] }),
    });
    signIn();
    renderRoute("/items/item-yt");
    expect(await screen.findByRole("heading", { level: 1, name: "YouTube 影片" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "關聯媒體／對齊時間軸…" })).toBeNull();
  });

  it("上傳本機影片並對齊時間後切換成 HTML5 播放器，且無無障礙違規", async () => {
    const state = setupSubtitleItem({
      routes: {
        "POST /api/items/{id}/media": () => {
          state.setAttached({
            kind: "upload",
            has_video: true,
            duration_s: 120,
          });
          return { attached_media: { kind: "upload", has_video: true, duration_s: 120 } };
        },
      },
    });
    signIn();
    const { container } = renderRoute("/items/item-sub");

    await userEvent.click(await screen.findByRole("button", { name: "關聯媒體／對齊時間軸…" }));
    const dialog = await screen.findByRole("dialog", { name: "關聯媒體與對齊時間軸" });
    await expectNoA11yViolations(dialog);

    const file = new File(["video-bytes"], "talk.mp4", { type: "video/mp4" });
    await userEvent.upload(within(dialog).getByLabelText("選擇影片或音訊檔"), file);
    await userEvent.type(within(dialog).getByLabelText("時間位移（毫秒，選填）"), "1500");
    await userEvent.click(within(dialog).getByRole("checkbox", { name: /依音訊靜音邊界對齊/ }));
    await userEvent.click(within(dialog).getByRole("button", { name: "關聯媒體" }));

    expect(await screen.findByText("已關聯媒體。")).toBeTruthy();
    const calls = state.api.calls("POST", "/api/items/item-sub/media");
    expect(calls).toHaveLength(1);
    const body = calls[0]!.init.body;
    expect(body).toBeInstanceOf(FormData);
    const fd = body as FormData;
    expect(fd.get("offset_ms")).toBe("1500");
    expect(fd.get("align_silence")).toBe("true");

    await waitFor(() => {
      const video = container.querySelector("video");
      expect(video).not.toBeNull();
      expect(video?.getAttribute("src")).toContain("/api/items/item-sub/media");
    });
  });

  it("以 YouTube 網址關聯後切換為 YouTube 播放器", async () => {
    const state = setupSubtitleItem({
      routes: {
        "POST /api/items/{id}/media": () => {
          state.setAttached({
            kind: "youtube",
            platform: "youtube",
            external_id: "dQw4w9WgXcQ",
            url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
            has_video: true,
          });
          return {
            attached_media: {
              kind: "youtube",
              platform: "youtube",
              external_id: "dQw4w9WgXcQ",
              has_video: true,
            },
          };
        },
      },
    });
    signIn();
    const { container } = renderRoute("/items/item-sub");

    await userEvent.click(await screen.findByRole("button", { name: "關聯媒體／對齊時間軸…" }));
    const dialog = await screen.findByRole("dialog", { name: "關聯媒體與對齊時間軸" });
    await userEvent.click(within(dialog).getByRole("radio", { name: "線上網址" }));

    // 線上網址模式應停用靜音對齊
    const alignBox = within(dialog).getByRole("checkbox", { name: /依音訊靜音邊界對齊/ });
    expect((alignBox as HTMLInputElement).disabled).toBe(true);

    await userEvent.type(
      within(dialog).getByLabelText("影片網址（YouTube 或 Bilibili）"),
      "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
    );
    await userEvent.type(within(dialog).getByLabelText("時間位移（毫秒，選填）"), "-500");
    await userEvent.click(within(dialog).getByRole("button", { name: "關聯媒體" }));

    await waitFor(() => {
      const iframe = container.querySelector("iframe");
      expect(iframe).not.toBeNull();
      expect(iframe?.src).toContain("youtube-nocookie.com/embed/dQw4w9WgXcQ");
    });
    const sent = JSON.parse(
      state.api.calls("POST", "/api/items/item-sub/media")[0]!.init.body as string,
    );
    expect(sent).toEqual({
      url: "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
      offset_ms: -500,
    });
  });

  it("僅調整時間軸會呼叫 retime 端點並處理 422 錯誤", async () => {
    let failOnce = true;
    const state = setupSubtitleItem({
      attached: { kind: "local", has_video: false, duration_s: 90 },
      routes: {
        "POST /api/items/{id}/subtitles/retime": () => {
          if (failOnce) {
            failOnce = false;
            return apiError(422, "invalid_request", "至少需要 offset_ms 或 align_silence。");
          }
          return { updated_count: 3 };
        },
      },
    });
    signIn();
    const { container } = renderRoute("/items/item-sub");

    // 本機純音訊關聯應渲染 <audio>
    await waitFor(() => {
      const audio = container.querySelector("audio");
      expect(audio).not.toBeNull();
      expect(audio?.getAttribute("src")).toContain("/api/items/item-sub/media");
    });

    await userEvent.click(screen.getByRole("button", { name: "關聯媒體／對齊時間軸…" }));
    const dialog = await screen.findByRole("dialog", { name: "關聯媒體與對齊時間軸" });
    await userEvent.click(within(dialog).getByRole("radio", { name: "僅調整時間軸" }));
    await userEvent.type(within(dialog).getByLabelText("時間位移（毫秒，選填）"), "200");
    await userEvent.click(within(dialog).getByRole("button", { name: "套用時間軸調整" }));

    expect(await within(dialog).findByText("至少需要 offset_ms 或 align_silence。")).toBeTruthy();

    await userEvent.click(within(dialog).getByRole("button", { name: "套用時間軸調整" }));
    expect(await screen.findByText("已同步對齊 3 份字幕產出。")).toBeTruthy();
    expect(state.api.calls("POST", "/api/items/item-sub/subtitles/retime")).toHaveLength(2);
  });

  it("從 sub: 代號路由替換 YouTube 會刷新播放器與快取，並阻擋不安全 URL scheme", async () => {
    const state = setupSubtitleItem({
      attached: {
        kind: "youtube",
        platform: "youtube",
        external_id: "oldVideo1111",
        url: "javascript:alert(1)",
        has_video: true,
      },
      routes: {
        "POST /api/items/{id}/media": () => {
          state.setAttached({
            kind: "youtube",
            platform: "youtube",
            external_id: "newVideo2222",
            url: "https://youtu.be/newVideo2222",
            has_video: true,
          });
          return {
            attached_media: {
              kind: "youtube",
              platform: "youtube",
              external_id: "newVideo2222",
              url: "https://youtu.be/newVideo2222",
              has_video: true,
            },
          };
        },
      },
    });
    signIn();
    const { container } = renderRoute("/items/sub:abc123");

    await waitFor(() => {
      expect(container.querySelector("iframe")?.src).toContain("embed/oldVideo1111");
    });
    expect(container.querySelector('a[href^="javascript:"]')).toBeNull();

    await userEvent.click(screen.getByRole("button", { name: "關聯媒體／對齊時間軸…" }));
    const dialog = await screen.findByRole("dialog", { name: "關聯媒體與對齊時間軸" });
    await userEvent.click(within(dialog).getByRole("radio", { name: "線上網址" }));
    await userEvent.type(
      within(dialog).getByLabelText("影片網址（YouTube 或 Bilibili）"),
      "https://youtu.be/newVideo2222",
    );
    await userEvent.click(within(dialog).getByRole("button", { name: "關聯媒體" }));

    await waitFor(() => {
      expect(container.querySelector("iframe")?.src).toContain("embed/newVideo2222");
    });
    expect(container.querySelector('a[href="https://youtu.be/newVideo2222"]')).not.toBeNull();
  });

  it("切換模式再切回上傳時應清空殘留的檔案狀態", async () => {
    setupSubtitleItem();
    signIn();
    renderRoute("/items/item-sub");

    await userEvent.click(await screen.findByRole("button", { name: "關聯媒體／對齊時間軸…" }));
    const dialog = await screen.findByRole("dialog", { name: "關聯媒體與對齊時間軸" });

    const file = new File(["video-bytes"], "talk.mp4", { type: "video/mp4" });
    await userEvent.upload(within(dialog).getByLabelText("選擇影片或音訊檔"), file);
    const submitBtn = within(dialog).getByRole("button", { name: "關聯媒體" });
    expect((submitBtn as HTMLButtonElement).disabled).toBe(false);

    // 切換至本機路徑再切回上傳：按鈕應恢復停用（必須重新選檔）
    await userEvent.click(within(dialog).getByRole("radio", { name: "本機路徑" }));
    await userEvent.click(within(dialog).getByRole("radio", { name: "上傳檔案" }));
    expect(
      (within(dialog).getByRole("button", { name: "關聯媒體" }) as HTMLButtonElement).disabled,
    ).toBe(true);
  });
});
