// 中文與英數之間的空格（repo 慣例）：緊貼中文的 placeholder 收到英數值時要補空格。
import i18next from "i18next";
import { describe, expect, it } from "vitest";

const CJK_LATIN = /[㐀-鿿][A-Za-z0-9]|[A-Za-z0-9][㐀-鿿]/;

describe("中文與英數之間的空格（placeholder 收到英數值）", () => {
  it.each(["zh-Hant", "zh-Hans"])("%s：佇列的類別名稱、花費分組、重新檢查、來源排序", (lng) => {
    const t = i18next.getFixedT(lng);
    for (const key of [
      "pauseClass",
      "resumeClass",
      "pausedClass",
      "resumedClass",
      "decrease",
      "increase",
      "limitOf",
    ]) {
      expect(t(`queue.${key}`, { cls: "LLM" })).not.toMatch(CJK_LATIN);
    }
    expect(t("costs.chartCaption", { group: "Provider" })).not.toMatch(CJK_LATIN);
    expect(t("item.better.reprobe", { what: "SponsorBlock", next: "x", until: "y" })).not.toMatch(
      /[㐀-鿿]SponsorBlock/,
    );
    expect(t("add.run.moveUp", { name: "Supadata" })).not.toMatch(CJK_LATIN);
    expect(t("add.run.moveDown", { name: "Supadata" })).not.toMatch(CJK_LATIN);
  });

  it("確切的輸出：英數補空格、中文不補、不改值的內文", () => {
    const t = i18next.getFixedT("zh-Hant");
    expect(t("queue.pauseClass", { cls: "LLM" })).toBe("暫停 LLM");
    expect(t("queue.pauseClass", { cls: "下載" })).toBe("暫停下載");
    expect(t("queue.pausedClass", { cls: "LLM" })).toBe("已暫停 LLM。");
    expect(t("queue.resumedClass", { cls: "LLM" })).toBe("LLM 已繼續處理。");
    expect(t("costs.chartCaption", { group: "日期" })).toBe("依日期的花費");
    expect(t("costs.chartCaption", { group: "Provider" })).toBe("依 Provider 的花費");
    expect(t("add.run.moveUp", { name: "Groq 語音轉錄" })).toBe("把 Groq 語音轉錄往前移");
    expect(t("add.run.moveUp", { name: "YouTube 人工字幕" })).toBe("把 YouTube 人工字幕往前移");
    expect(i18next.getFixedT("en")("queue.pauseClass", { cls: "LLM" })).toBe("Pause LLM");
  });
});
