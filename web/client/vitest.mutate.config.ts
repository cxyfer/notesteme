/// <reference types="vitest/config" />
import fs from "node:fs";
import { fileURLToPath } from "node:url";

import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const sharedSrc =
  [
    fileURLToPath(new URL("../shared/src", import.meta.url)),
    fileURLToPath(new URL("../../../shared/src", import.meta.url)),
  ].find((p) => fs.existsSync(p)) ?? fileURLToPath(new URL("../shared/src", import.meta.url));

// Stryker 專用 Vitest 設定：明確覆蓋 test.include 只跑核心純邏輯單元／屬性測試，
// 避免 mergeConfig 串接陣列而重跑 80 個整頁 UI 整合測試。
export default defineConfig({
  plugins: [react()],
  resolve: {
    alias: { "@shared": sharedSrc },
    dedupe: ["react", "react-dom"],
  },
  test: {
    environment: "jsdom",
    setupFiles: ["./src/test/setup.ts"],
    include: [
      "src/api/*.test.ts",
      "src/events/*.test.ts",
      "src/notes/*.test.{ts,tsx}",
      "src/shared/*.test.ts",
      "src/theme/*.test.ts",
      "src/i18n/*.test.ts",
    ],
    maxWorkers: 1,
    testTimeout: 15_000,
  },
});
