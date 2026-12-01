import { fireEvent, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { layoutTicks, StatusBand, tickInterval, type StatusBandStage } from "@shared";

import { formatTimecode } from "../i18n";
import { expectNoA11yViolations } from "../test/axe";

const stages: StatusBandStage[] = [
  { key: "transcript", status: "done", label: "字幕：完成" },
  {
    key: "correct",
    status: "running",
    label: "校正：處理中",
    segments: [
      { from: 0, to: 300, status: "done" },
      { from: 300, to: 400, status: "running" },
    ],
  },
  { key: "translate", status: "skipped", label: "翻譯：已略過" },
];

const fmt = (s: number) => `${Math.floor(s / 60)}:${String(Math.floor(s % 60)).padStart(2, "0")}`;

function Controlled({ onSeek }: { onSeek?: (s: number) => void }) {
  const [pos, setPos] = useState(60);
  return (
    <StatusBand
      variant="full"
      stages={stages}
      label="時間帶"
      durationS={900}
      position={pos}
      formatTime={fmt}
      valueText={(t) => `播放位置 ${t}`}
      onSeek={(s) => {
        setPos(s);
        onSeek?.(s);
      }}
    />
  );
}

describe("StatusBand variant=full", () => {
  it("是 role=slider，aria-valuetext 是時間碼；沒有 axe 問題", async () => {
    const { container } = render(<Controlled />);
    const slider = screen.getByRole("slider", { name: "時間帶" });
    expect(slider.getAttribute("aria-valuemax")).toBe("900");
    expect(slider.getAttribute("aria-valuenow")).toBe("60");
    expect(slider.getAttribute("aria-valuetext")).toBe("播放位置 1:00");
    await expectNoA11yViolations(container);
  });

  it("方向鍵移動 5 秒、PageUp 30 秒、Home／End 到頭尾，且不超出範圍", async () => {
    const onSeek = vi.fn();
    render(<Controlled onSeek={onSeek} />);
    const slider = screen.getByRole("slider");
    slider.focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onSeek).toHaveBeenLastCalledWith(65);
    await userEvent.keyboard("{ArrowLeft}{ArrowLeft}");
    expect(onSeek).toHaveBeenLastCalledWith(55);
    await userEvent.keyboard("{PageUp}");
    expect(onSeek).toHaveBeenLastCalledWith(85);
    await userEvent.keyboard("{End}");
    expect(onSeek).toHaveBeenLastCalledWith(900);
    await userEvent.keyboard("{ArrowRight}");
    expect(onSeek).toHaveBeenLastCalledWith(900);
    await userEvent.keyboard("{Home}");
    expect(onSeek).toHaveBeenLastCalledWith(0);
    expect(slider.getAttribute("aria-valuetext")).toBe("播放位置 0:00");
  });

  it("點擊依位置換算成時間；hover 顯示時間碼與說明", () => {
    const onSeek = vi.fn();
    render(
      <StatusBand
        variant="full"
        stages={stages}
        label="x"
        durationS={1000}
        formatTime={fmt}
        describeTime={(s) => (s >= 500 ? "後半段的字幕" : "")}
        describeLang="zh-Hans"
        onSeek={onSeek}
      />,
    );
    const slider = screen.getByRole("slider");
    slider.getBoundingClientRect = () =>
      ({ left: 100, width: 200, top: 0, height: 100, right: 300, bottom: 100 }) as DOMRect;
    fireEvent.click(slider, { clientX: 150 });
    expect(onSeek).toHaveBeenCalledWith(250);
    fireEvent.pointerMove(slider, { clientX: 250 });
    const text = screen.getByText("後半段的字幕");
    expect(text.getAttribute("lang")).toBe("zh-Hans");
    expect(screen.getByText("12:30")).toBeTruthy();
    fireEvent.pointerLeave(slider);
    expect(screen.queryByText("後半段的字幕")).toBeNull();
  });

  it("標籤逐列顯示文字（不只靠顏色）；略過的步驟不畫；處理範圍畫在底軌", () => {
    const { container } = render(<Controlled />);
    const labels = [...container.querySelectorAll(".sband__label")].map((e) => e.textContent);
    expect(labels).toEqual(["字幕：完成", "校正：處理中"]);
    expect(container.querySelectorAll(".sband__range--running")).toHaveLength(1);
    expect(container.querySelector(".sband__playhead")).toBeTruthy();
  });

  it("沒有長度時停用 slider", async () => {
    const onSeek = vi.fn();
    render(
      <StatusBand variant="full" stages={stages} label="x" durationS={null} onSeek={onSeek} />,
    );
    const slider = screen.getByRole("slider");
    expect(slider.getAttribute("aria-disabled")).toBe("true");
    slider.focus();
    await userEvent.keyboard("{ArrowRight}");
    expect(onSeek).not.toHaveBeenCalled();
  });

  it("刻度間距讓整條大約 4～10 個刻度", () => {
    expect(tickInterval(60)).toBe(10);
    expect(tickInterval(933)).toBe(120);
    expect(tickInterval(7200)).toBe(900);
  });
});

describe("StatusBand variant=full 的選用互動（章節、拖曳選取）", () => {
  function band(over: Partial<Parameters<typeof StatusBand>[0]> = {}) {
    const utils = render(
      <StatusBand
        variant="full"
        stages={stages}
        label="x"
        durationS={1000}
        formatTime={fmt}
        {...over}
      />,
    );
    const slider = screen.getByRole("slider");
    slider.getBoundingClientRect = () =>
      ({ left: 100, width: 200, top: 0, height: 100, right: 300, bottom: 100 }) as DOMRect;
    return { ...utils, slider };
  }

  it("hover 顯示章節名稱（在字幕句之前）", () => {
    const { slider } = band({
      chapterAt: (s) => (s >= 500 ? "第二章" : ""),
      describeTime: () => "那一句",
    });
    fireEvent.pointerMove(slider, { clientX: 250 });
    const chapter = screen.getByText("第二章");
    expect(chapter.className).toBe("sband__hover-chapter");
    expect(chapter.nextElementSibling?.textContent).toBe("那一句");
    fireEvent.pointerMove(slider, { clientX: 120 });
    expect(screen.queryByText("第二章")).toBeNull();
  });

  it("Shift + ←／→ 交給 onShiftStep，不移動 5 秒；沒有 onShiftStep 時照舊", async () => {
    const onSeek = vi.fn();
    const onShiftStep = vi.fn();
    const { slider, unmount } = band({ onSeek, onShiftStep, position: 100 });
    slider.focus();
    await userEvent.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(onShiftStep).toHaveBeenLastCalledWith(1);
    await userEvent.keyboard("{Shift>}{ArrowLeft}{/Shift}");
    expect(onShiftStep).toHaveBeenLastCalledWith(-1);
    expect(onSeek).not.toHaveBeenCalled();
    unmount();
    const plain = band({ onSeek, position: 100 });
    plain.slider.focus();
    await userEvent.keyboard("{Shift>}{ArrowRight}{/Shift}");
    expect(onSeek).toHaveBeenLastCalledWith(105);
  });

  it("拖曳選取範圍：超過門檻才算，選取後的 click 不移動播放頭；短距離仍是點擊", () => {
    const onSeek = vi.fn();
    const onSelectRange = vi.fn();
    const { slider, container, rerender } = band({ onSeek, onSelectRange });
    fireEvent.pointerDown(slider, { clientX: 250, button: 0, pointerId: 1, isPrimary: true });
    fireEvent.pointerMove(slider, { clientX: 150, pointerId: 1 });
    expect(container.querySelector(".sband__selection")).toBeTruthy();
    fireEvent.pointerUp(slider, { clientX: 150, pointerId: 1 });
    fireEvent.click(slider, { clientX: 150 });
    expect(onSelectRange).toHaveBeenCalledWith(250, 750);
    expect(onSeek).not.toHaveBeenCalled();
    // 拖曳結束後不再自己畫；由 selection 控制
    expect(container.querySelector(".sband__selection")).toBeNull();
    rerender(
      <StatusBand
        variant="full"
        stages={stages}
        label="x"
        durationS={1000}
        formatTime={fmt}
        onSeek={onSeek}
        onSelectRange={onSelectRange}
        selection={{ from: 250, to: 750 }}
      />,
    );
    const sel = container.querySelector<HTMLElement>(".sband__selection")!;
    expect(sel.style.left).toBe("25%");
    expect(sel.style.width).toBe("50%");

    fireEvent.pointerDown(slider, { clientX: 200, button: 0, pointerId: 2, isPrimary: true });
    fireEvent.pointerMove(slider, { clientX: 202, pointerId: 2 });
    fireEvent.pointerUp(slider, { clientX: 202, pointerId: 2 });
    fireEvent.click(slider, { clientX: 202 });
    expect(onSelectRange).toHaveBeenCalledTimes(1);
    expect(onSeek).toHaveBeenCalledWith(510);
  });

  it("沒有 onSelectRange 時拖曳不選取", () => {
    const onSeek = vi.fn();
    const { slider, container } = band({ onSeek });
    fireEvent.pointerDown(slider, { clientX: 250, button: 0, pointerId: 1, isPrimary: true });
    fireEvent.pointerMove(slider, { clientX: 150, pointerId: 1 });
    expect(container.querySelector(".sband__selection")).toBeNull();
  });
});

describe("StatusBand variant=full 的時間刻度不重疊（窄螢幕、結尾附近）", () => {
  const GAP = 8; // TICK_GAP_PX
  // jsdom 不排版：只給刻度列與刻度標籤尺寸（仿 test/setup.ts 對 .vlist 的作法）
  function stubLayout(trackPx: number, labelPx: number) {
    const cw = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "clientWidth")!.get!;
    const ow = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "offsetWidth")!.get!;
    vi.spyOn(HTMLElement.prototype, "clientWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.classList.contains("sband__ticks") ? trackPx : (cw.call(this) as number);
    });
    vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockImplementation(function (
      this: HTMLElement,
    ) {
      return this.classList.contains("sband__tick") ? labelPx : (ow.call(this) as number);
    });
  }
  afterEach(() => vi.restoreAllMocks());

  // 依 CSS 的對齊規則算每個標籤的 [left, right]：第一個（left 0%）靠左、結尾靠右、其餘置中
  function spans(container: HTMLElement, trackPx: number, labelPx: number) {
    return [...container.querySelectorAll<HTMLElement>(".sband__tick")].map((el, i) => {
      const x = (parseFloat(el.style.left) / 100) * trackPx;
      const left = el.classList.contains("sband__tick--end")
        ? x - labelPx
        : i === 0 && x === 0
          ? x
          : x - labelPx / 2;
      return { text: el.textContent, left, right: left + labelPx };
    });
  }
  function expectNoOverlap(s: ReturnType<typeof spans>) {
    for (let i = 1; i < s.length; i++)
      expect(
        s[i]!.left - s[i - 1]!.right,
        `${s[i - 1]!.text} 與 ${s[i]!.text}`,
      ).toBeGreaterThanOrEqual(GAP);
  }
  const renderBand = (d: number) =>
    render(
      <StatusBand
        variant="full"
        stages={stages}
        label="x"
        durationS={d}
        formatTime={formatTimecode}
      />,
    );

  it("390px 手機（刻度列 286px）、37:41：沒有「35:0037:41」，0 與結尾都在", () => {
    stubLayout(286, 30);
    const { container } = renderBand(2261);
    const s = spans(container, 286, 30);
    expect(s[0]!.text).toBe("00:00");
    expect(s.at(-1)!.text).toBe("37:41");
    expect(s.map((x) => x.text)).not.toContain("35:00");
    expectNoOverlap(s);
  });

  it("長片的 h:mm:ss 標籤在窄螢幕加大間距", () => {
    stubLayout(286, 40);
    const { container } = renderBand(7200);
    expectNoOverlap(spans(container, 286, 40));
  });

  it("桌面寬度也省略緊貼結尾的刻度（10:05 的 10:00）", () => {
    stubLayout(800, 30);
    const { container } = renderBand(605);
    const s = spans(container, 800, 30);
    expect(s.map((x) => x.text)).not.toContain("10:00");
    expect(s.at(-1)!.text).toBe("10:05");
    expectNoOverlap(s);
  });

  it("桌面寬度、37:41 時刻度和以前一樣（不過度省略）", () => {
    stubLayout(800, 30);
    const { container } = renderBand(2261);
    expect([...container.querySelectorAll(".sband__tick")].map((e) => e.textContent)).toEqual([
      "00:00",
      "05:00",
      "10:00",
      "15:00",
      "20:00",
      "25:00",
      "30:00",
      "35:00",
      "37:41",
    ]);
  });

  it("量不到寬度時（jsdom 預設）維持舊的刻度集合", () => {
    const { container } = renderBand(2261);
    expect(container.querySelectorAll(".sband__tick")).toHaveLength(9);
  });

  it("layoutTicks：步距、省略與退化情況", () => {
    expect(layoutTicks(2261, 286, 30).map((k) => k.t)).toEqual([0, 600, 1200, 1800, 2261]);
    // 第一個置中的刻度多讓半個標籤：不會只省略 05:00 而留下不均的間距
    expect(layoutTicks(2261, 286, 25).map((k) => k.t)).toEqual([0, 600, 1200, 1800, 2261]);
    const old = layoutTicks(2261, 0, 0);
    expect(old).toHaveLength(9);
    expect(old.at(-1)).toEqual({ t: 2261, edge: "end" });
    expect(layoutTicks(100, 50, 30)).toEqual([{ t: 100, edge: "end" }]);
    expect(layoutTicks(0, 286, 30)).toEqual([]);
  });
});
