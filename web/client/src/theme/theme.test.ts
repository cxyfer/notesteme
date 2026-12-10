// applyTheme 同步 index.html 的 theme-color：手動選擇主題時只留下對應的那一個。
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { applyTheme, currentTheme, isTheme, readTheme, saveTheme, subscribeTheme } from "./theme";

describe("applyTheme 與 theme-color", () => {
  let metas: HTMLMetaElement[] = [];
  beforeEach(() => {
    localStorage.clear();
    metas = (["light", "dark"] as const).map((scheme) => {
      const m = document.createElement("meta");
      m.name = "theme-color";
      m.dataset.scheme = scheme;
      m.media = `(prefers-color-scheme: ${scheme})`;
      document.head.append(m);
      return m;
    });
  });
  afterEach(() => {
    for (const m of metas) m.remove();
    localStorage.clear();
    saveTheme("system");
  });

  it("手動選深色：只有深色的 meta 生效；回到跟隨系統時還原並清除 data-theme", () => {
    const [light, dark] = metas;
    applyTheme("dark");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(light!.media).toBe("not all");
    expect(dark!.media).toBe("all");
    applyTheme("light");
    expect(document.documentElement.dataset.theme).toBe("light");
    expect(light!.media).toBe("all");
    expect(dark!.media).toBe("not all");
    applyTheme("system");
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(light!.media).toBe("(prefers-color-scheme: light)");
    expect(dark!.media).toBe("(prefers-color-scheme: dark)");
  });

  it("isTheme 與 readTheme 驗證合法值並於非法或例外時退回 system", () => {
    expect(isTheme("system")).toBe(true);
    expect(isTheme("light")).toBe(true);
    expect(isTheme("dark")).toBe(true);
    expect(isTheme("sepia")).toBe(false);
    expect(isTheme(null)).toBe(false);

    expect(readTheme()).toBe("system");
    localStorage.setItem("notesteme.theme", "dark");
    expect(readTheme()).toBe("dark");
    localStorage.setItem("notesteme.theme", "bogus");
    expect(readTheme()).toBe("system");

    const spy = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("denied");
    });
    expect(readTheme()).toBe("system");
    spy.mockRestore();
  });

  it("saveTheme 同步 localStorage、currentTheme 與訂閱者，退訂後不再通知", () => {
    const onChange = vi.fn();
    const unsub = subscribeTheme(onChange);

    saveTheme("dark");
    expect(localStorage.getItem("notesteme.theme")).toBe("dark");
    expect(currentTheme()).toBe("dark");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(onChange).toHaveBeenCalledTimes(1);

    saveTheme("system");
    expect(localStorage.getItem("notesteme.theme")).toBeNull();
    expect(currentTheme()).toBe("system");
    expect(document.documentElement.dataset.theme).toBeUndefined();
    expect(onChange).toHaveBeenCalledTimes(2);

    unsub();
    saveTheme("light");
    expect(onChange).toHaveBeenCalledTimes(2);
  });
});
