// applyTheme 同步 index.html 的 theme-color：手動選擇主題時只留下對應的那一個。
import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { applyTheme } from "./theme";

describe("applyTheme 與 theme-color", () => {
  let metas: HTMLMetaElement[] = [];
  beforeEach(() => {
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
    applyTheme("system");
  });

  it("手動選深色：只有深色的 meta 生效；回到跟隨系統時還原", () => {
    const [light, dark] = metas;
    applyTheme("dark");
    expect(document.documentElement.dataset.theme).toBe("dark");
    expect(light!.media).toBe("not all");
    expect(dark!.media).toBe("all");
    applyTheme("light");
    expect(light!.media).toBe("all");
    expect(dark!.media).toBe("not all");
    applyTheme("system");
    expect(light!.media).toBe("(prefers-color-scheme: light)");
    expect(dark!.media).toBe("(prefers-color-scheme: dark)");
  });
});
