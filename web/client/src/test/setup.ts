import { cleanup, configure } from "@testing-library/react";
import { afterEach, beforeEach, vi } from "vitest";

import i18next from "i18next";

import { initI18n } from "../i18n";

initI18n("zh-Hant");

// findBy*／waitFor 預設只等 1 秒：機器負載高時（多個 child、e2e 同時跑），整頁的 lazy route 加上資料
// 讀取會超過 1 秒，媒體庫的測試在 findByRole 失敗。測試本身的上限是 15 秒（vite.config.ts 的 testTimeout）。
configure({ asyncUtilTimeout: 5_000 });

// jsdom 沒有實作 scrollTo（TanStack Router 的捲動還原會呼叫它）。
window.scrollTo = () => {};
// jsdom 沒有 pointer capture（Radix Toast 的滑動關閉會呼叫）。
Element.prototype.hasPointerCapture ??= () => false;
Element.prototype.releasePointerCapture ??= () => {};

// jsdom 的 Range 沒有排版相關的方法（CodeMirror 量測游標位置時會呼叫）。
const emptyRects = () => Object.assign([], { item: () => null }) as unknown as DOMRectList;
const emptyRect = () => new DOMRect(0, 0, 0, 0);
Range.prototype.getClientRects ??= emptyRects;
Range.prototype.getBoundingClientRect ??= emptyRect;

// jsdom 沒有 ResizeObserver（虛擬列表用它量捲動容器）。
class NoopResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
(globalThis as unknown as { ResizeObserver: unknown }).ResizeObserver ??= NoopResizeObserver;

// jsdom 不排版，clientHeight 一律是 0，虛擬列表會一列都不渲染。
// 只給虛擬列表的捲動容器（.vlist）一個固定的可視範圍：800×1000px。
for (const [prop, size] of [
  ["clientHeight", 800],
  ["clientWidth", 1000],
] as const) {
  const base = Object.getOwnPropertyDescriptor(Element.prototype, prop);
  Object.defineProperty(HTMLElement.prototype, prop, {
    configurable: true,
    get(this: HTMLElement) {
      if (this.classList.contains("vlist")) return size;
      return (base?.get?.call(this) as number | undefined) ?? 0;
    },
  });
}

// jsdom 沒有 EventSource：用什麼都不做的替身，個別測試需要時再換成 FakeEventSource。
class SilentEventSource {
  static readonly CONNECTING = 0;
  static readonly OPEN = 1;
  static readonly CLOSED = 2;
  readyState = 0;
  onopen: ((e: Event) => void) | null = null;
  onerror: ((e: Event) => void) | null = null;
  constructor(public url: string) {}
  addEventListener() {}
  removeEventListener() {}
  close() {
    this.readyState = 2;
  }
}
if (!("EventSource" in globalThis)) {
  (globalThis as unknown as { EventSource: unknown }).EventSource = SilentEventSource;
}

// jsdom 沒有實作 URL.createObjectURL / revokeObjectURL，全域提供可控替身並在每個測試前重置。
let objectUrlCounter = 0;
function installObjectUrlMocks() {
  objectUrlCounter = 0;
  URL.createObjectURL = vi.fn(() => `blob:test-preview-${++objectUrlCounter}`);
  URL.revokeObjectURL = vi.fn();
}
installObjectUrlMocks();

beforeEach(async () => {
  installObjectUrlMocks();
  await i18next.changeLanguage("zh-Hant");
});

afterEach(() => {
  cleanup();
  installObjectUrlMocks();
  document.cookie.split(";").forEach((c) => {
    const name = c.split("=")[0]?.trim();
    if (name) document.cookie = `${name}=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/`;
  });
  localStorage.clear();
});
