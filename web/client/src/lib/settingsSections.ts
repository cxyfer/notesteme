// 設定頁分區清單（獨立模組供 router.tsx 導向第一個分區而不將整份 SettingsPage 拉進初始 bundle，NFR-PERF-10）。
export const SETTINGS_SECTIONS = [
  "services",
  "accounts",
  "language",
  "outputs",
  "agent",
  "notifications",
  "budget",
  "glossary",
  "system",
  "hub",
  "config",
  "appearance",
  "bookmarklet",
  "login",
] as const;

export type SettingsSection = (typeof SETTINGS_SECTIONS)[number];
