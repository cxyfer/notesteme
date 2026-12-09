// web/shared/src/LoginBackdrop.tsx：登入頁（Client、Hub）的背景時間帶。
import { act, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { BACKDROP_MOBILE_MAX, backdropGeometry, LoginBackdrop } from "@shared/LoginBackdrop";

import { expectNoA11yViolations } from "../test/axe";

afterEach(() => vi.unstubAllGlobals());

function numbers(g: ReturnType<typeof backdropGeometry>) {
  return JSON.stringify(g)
    .match(/-?\d+(\.\d+)?|NaN|Infinity/g)!
    .map(Number);
}

describe("LoginBackdrop", () => {
  it("純裝飾：aria-hidden、不能聚焦、不呼叫任何 API（axe 無違規）", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    const { container } = render(
      <main>
        <h1>登入</h1>
        <LoginBackdrop />
      </main>,
    );
    const root = container.querySelector(".login__backdrop")!;
    expect(root.getAttribute("aria-hidden")).toBe("true");
    expect(root.querySelector("svg")?.getAttribute("focusable")).toBe("false");
    expect(root.querySelectorAll("a, button, input, [tabindex]")).toHaveLength(0);
    // 不拉伸：沒有 preserveAspectRatio="none"
    expect(root.querySelector("svg")?.getAttribute("preserveAspectRatio")).toBeNull();
    // 時間軸、說話密度、步驟帶（含「完成中」的一段）、關鍵畫面、播放頭都畫出來
    expect(root.querySelectorAll(".login__axis text").length).toBeGreaterThan(1);
    expect(root.querySelector(".login__density")?.getAttribute("d")).toMatch(/^M[\d.]+ [\d.]+ L/);
    expect(root.querySelectorAll(".login__band--done")).toHaveLength(3);
    expect(root.querySelectorAll(".login__band--active")).toHaveLength(1);
    expect(root.querySelectorAll(".login__frame")).toHaveLength(6);
    expect(root.querySelector(".login__playhead")).toBeTruthy();
    expect(fetchMock).not.toHaveBeenCalled();
    await expectNoA11yViolations(container);
  });

  it("量不到大小（jsdom）時用預設大小；量到之後 viewBox 等於像素大小，ResizeObserver 觸發時重畫", () => {
    let notify: (() => void) | undefined;
    vi.stubGlobal(
      "ResizeObserver",
      class {
        constructor(cb: () => void) {
          notify = cb;
        }
        observe() {}
        disconnect() {}
      },
    );
    const { container } = render(<LoginBackdrop />);
    const root = container.querySelector<HTMLElement>(".login__backdrop")!;
    const svg = root.querySelector("svg")!;
    expect(svg.getAttribute("viewBox")).toBe("0 0 1280 800");

    Object.defineProperty(root, "clientWidth", { configurable: true, value: 390 });
    Object.defineProperty(root, "clientHeight", { configurable: true, value: 844 });
    act(() => notify!());
    expect(svg.getAttribute("viewBox")).toBe("0 0 390 844");
    // 播放頭貫穿整個高度
    expect(root.querySelector(".login__playhead")?.getAttribute("height")).toBe("844");
  });

  it("滿版多軌：主軌道與上下輔助軌道滿寬（0..W）並鋪滿上下視窗，且具備無縫走帶層", () => {
    const g = backdropGeometry(1280, 800);
    // 主軌道滿寬無左右內縮
    expect(g.track.x).toBe(0);
    expect(g.track.width).toBe(1280);
    expect(g.gridLines.length).toBeGreaterThan(0);
    // 上下輔助軌道至少覆蓋到頂緣與底緣之外
    expect(g.lanes.length).toBeGreaterThanOrEqual(4);
    const topMost = Math.min(...g.lanes.map((l) => l.track.y));
    const bottomMost = Math.max(...g.lanes.map((l) => l.track.y + l.track.height));
    expect(topMost).toBeLessThan(0);
    expect(bottomMost).toBeGreaterThan(800);
    for (const lane of g.lanes) {
      expect(lane.track.x).toBe(0);
      expect(lane.track.width).toBe(1280);
      expect(lane.durationS).toBeGreaterThan(0);
    }

    const { container } = render(<LoginBackdrop />);
    const root = container.querySelector(".login__backdrop")!;
    expect(root.querySelectorAll(".login__lane").length).toBeGreaterThanOrEqual(4);
    expect(root.querySelectorAll(".login__drift use").length).toBeGreaterThanOrEqual(5);
    expect(root.querySelector(".login__playhead-group")).toBeTruthy();
    expect(root.querySelector(".login__develop")).toBeTruthy();
  });

  it("幾何是固定的（同樣的大小畫出一樣的圖），沒有 NaN，都在畫面範圍內", () => {
    for (const [w, h] of [
      [1280, 800],
      [390, 844],
      [BACKDROP_MOBILE_MAX, 600],
      [1, 1],
    ] as const) {
      const a = backdropGeometry(w, h);
      expect(backdropGeometry(w, h)).toEqual(a);
      for (const n of numbers(a)) expect(Number.isFinite(n)).toBe(true);
      expect(a.playheadX).toBeGreaterThanOrEqual(0);
      expect(a.playheadX).toBeLessThanOrEqual(a.width);
    }
  });

  it("桌面：時間帶在中央、每 2 分鐘一個標籤；手機：時間帶在 34% 高度（玻璃上緣的後方）、每 5 分鐘一個標籤", () => {
    const desk = backdropGeometry(1280, 800);
    const deskMid = desk.track.y + desk.track.height / 2;
    expect(Math.abs(deskMid + 20 - 400)).toBeLessThan(1);
    expect(desk.ticks.filter((t) => t.label).map((t) => t.label)).toEqual([
      "00:00",
      "02:00",
      "04:00",
      "06:00",
      "08:00",
      "10:00",
    ]);
    const phone = backdropGeometry(390, 844);
    const phoneMid = phone.track.y + phone.track.height / 2;
    expect(Math.abs(phoneMid + 20 - 844 * 0.34)).toBeLessThan(1);
    expect(phone.ticks.filter((t) => t.label).map((t) => t.label)).toEqual([
      "00:00",
      "05:00",
      "10:00",
    ]);
  });

  it("手機與否、時間帶中線以實際版面為準：容器比視窗窄（Hub 的 .main 留白）也跟 CSS 一致", () => {
    // 容器 508px 但 @media (max-width: 520px) 不成立：用桌面配置
    const desk = backdropGeometry(508, 800, { mobile: false });
    expect(Math.abs(desk.track.y + desk.track.height / 2 + 20 - 400)).toBeLessThan(1);
    expect(desk.ticks.filter((t) => t.label)).toHaveLength(6);
    // 手機：中線等於 .login 實際的 padding-top（卡片上緣），不是高度的 34%
    const phone = backdropGeometry(358, 1200, { mobile: true, mid: 287 });
    expect(Math.abs(phone.track.y + phone.track.height / 2 + 20 - 287)).toBeLessThan(1);
    expect(phone.ticks.filter((t) => t.label)).toHaveLength(3);
  });

  it("元件以 matchMedia 判斷手機，讀父層 .login 的 padding-top 當時間帶中線；視窗 resize 時重量", () => {
    let mobile = true;
    vi.stubGlobal("matchMedia", (q: string) => ({ media: q, matches: mobile }));
    const { container } = render(
      <div style={{ paddingTop: "287px" }}>
        <LoginBackdrop />
      </div>,
    );
    const root = container.querySelector<HTMLElement>(".login__backdrop")!;
    Object.defineProperty(root, "clientWidth", { configurable: true, value: 540 });
    Object.defineProperty(root, "clientHeight", { configurable: true, value: 1200 });
    const trackMid = () => {
      const r = root.querySelector(".login__track")!;
      return Number(r.getAttribute("y")) + Number(r.getAttribute("height")) / 2 + 20;
    };
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });
    // 容器寬 540 > 520，但 matchMedia 成立：手機配置，中線在 padding-top
    expect(Math.abs(trackMid() - 287)).toBeLessThan(1);
    mobile = false;
    act(() => {
      window.dispatchEvent(new Event("resize"));
    });
    expect(Math.abs(trackMid() - 600)).toBeLessThan(1);
  });
});
