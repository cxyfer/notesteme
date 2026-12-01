import { cleanup, configure } from "@testing-library/react";
import i18next from "i18next";
import { afterEach, beforeEach } from "vitest";

import { initI18n } from "../i18n";

initI18n("zh-Hant");

// findBy*／waitFor 預設只等 1 秒：機器負載高時（多個 child、e2e 同時跑），整頁的 lazy route 加上資料
// 讀取會超過 1 秒，媒體庫的測試在 findByRole 失敗。測試本身的上限是 15 秒（vite.config.ts 的 testTimeout）。
configure({ asyncUtilTimeout: 5_000 });

// jsdom 沒有 scrollTo、pointer capture、ResizeObserver、scrollIntoView。
window.scrollTo = () => {};
Element.prototype.hasPointerCapture ??= () => false;
Element.prototype.releasePointerCapture ??= () => {};
Element.prototype.scrollIntoView ??= () => {};
class NoopResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}
(globalThis as unknown as { ResizeObserver: unknown }).ResizeObserver ??= NoopResizeObserver;

beforeEach(async () => {
  await i18next.changeLanguage("zh-Hant");
});

afterEach(() => {
  cleanup();
  document.cookie.split(";").forEach((c) => {
    const name = c.split("=")[0]?.trim();
    if (name) document.cookie = `${name}=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/`;
  });
  localStorage.clear();
  sessionStorage.clear();
});
