// reasonLabel：停住或失敗的原因代碼 → 在地化文字，認不得的代碼不顯示原文。
import i18next from "i18next";
import { describe, expect, it } from "vitest";

import { reasonLabel } from "./stageView";

describe("reasonLabel", () => {
  const t = i18next.getFixedT("zh-Hant");
  it("認得的錯誤類別用字典", () => {
    expect(reasonLabel(t, "retryable", "failed")).toBe("暫時錯誤");
    expect(reasonLabel(t, "budget_blocked", "budget_blocked")).toBe("超出預算");
  });
  it("awaiting_user 用狀態文字", () => {
    expect(reasonLabel(t, "awaiting_user", "needs_action")).toBe("等你決定");
  });
  it("認不得的代碼或沒有代碼時不顯示原文，改用 fallback 狀態", () => {
    expect(reasonLabel(t, "transient", "failed")).toBe("失敗");
    expect(reasonLabel(t, undefined, "needs_action")).toBe("需要你處理");
    expect(reasonLabel(t, "", "failed")).toBe("失敗");
  });
});
