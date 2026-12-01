// 頁面層級的動作放在標題列右側的 .page__actions（pages.md 開頭的頁首規則，2026-12-01）。
import { screen } from "@testing-library/react";
import { expect } from "vitest";

export async function expectHeaderAction(name: string) {
  const button = await screen.findByRole("button", { name });
  const actions = button.closest(".page__actions");
  expect(actions, `「${name}」不在 .page__actions 裡`).not.toBeNull();
  expect(actions!.parentElement!.classList.contains("page__head")).toBe(true);
}
