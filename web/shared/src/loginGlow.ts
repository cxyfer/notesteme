// 登入頁玻璃卡片跟著指標的柔光（login-glass.css 的 .login__card::after）：只回應使用者的指標，不會自己動。
// 觸控不畫（CSS 也在 coarse 指標與 prefers-reduced-motion 時關掉）。直接寫 CSS 變數，不經過 React state。
import type { PointerEvent } from "react";

export function followGlassGlow(e: PointerEvent<HTMLElement>) {
  if (e.pointerType === "touch") return;
  const el = e.currentTarget;
  const r = el.getBoundingClientRect();
  el.style.setProperty("--glow-x", `${Math.round(e.clientX - r.left)}px`);
  el.style.setProperty("--glow-y", `${Math.round(e.clientY - r.top)}px`);
  el.style.setProperty("--glow-opacity", "1");
}

export function resetGlassGlow(e: PointerEvent<HTMLElement>) {
  if (e.pointerType === "touch") return;
  e.currentTarget.style.setProperty("--glow-opacity", "0.45");
}
