// ESLint（flat config）。重點規則：
//   - Type-aware 規則（no-floating-promises、no-misused-promises、switch-exhaustiveness-check 等）。
//   - react-hooks：hooks 的規則。
//   - i18next/no-literal-string：JSX 中不可寫死使用者可見的字串（NFR-I18N-1），一律用 t()。
//   - 禁止 dangerouslySetInnerHTML（NFR-SEC-2）與 eval／new Function（CSP 不允許 unsafe-eval）。
//   - 邊界規則：除 API client 與 SSE 外禁止裸呼叫 fetch；web/shared 不可反向匯入 client／hub。
import path from "node:path";
import { fileURLToPath } from "node:url";

import js from "@eslint/js";
import i18next from "eslint-plugin-i18next";
import reactHooks from "eslint-plugin-react-hooks";
import globals from "globals";
import tseslint from "typescript-eslint";

const tsconfigDir = path.dirname(fileURLToPath(import.meta.url));

export default tseslint.config(
  {
    ignores: [
      "dist",
      "node_modules",
      "coverage",
      ".stryker-tmp",
      "src/api/schema.d.ts",
      "e2e/.out",
    ],
  },
  js.configs.recommended,
  ...tseslint.configs.recommended,
  {
    files: ["**/*.{ts,tsx}"],
    languageOptions: {
      globals: globals.browser,
      parserOptions: {
        project: "./tsconfig.json",
        tsconfigRootDir: tsconfigDir,
      },
    },
    plugins: { "react-hooks": reactHooks, i18next },
    rules: {
      ...reactHooks.configs.recommended.rules,
      "@typescript-eslint/await-thenable": "error",
      "@typescript-eslint/no-base-to-string": "error",
      "@typescript-eslint/no-floating-promises": "error",
      "@typescript-eslint/no-for-in-array": "error",
      "@typescript-eslint/no-misused-promises": [
        "error",
        { checksVoidReturn: { attributes: false } },
      ],
      "@typescript-eslint/switch-exhaustiveness-check": [
        "error",
        { considerDefaultExhaustiveForUnions: true },
      ],
      "no-eval": "error",
      "no-implied-eval": "error",
      "no-new-func": "error",
      "no-restricted-globals": [
        "error",
        {
          name: "fetch",
          message:
            "請透過 src/api/client.ts 發送請求（統一處理 Accept-Language、CSRF 與版本標頭）。",
        },
      ],
      "no-restricted-syntax": [
        "error",
        {
          selector: "JSXAttribute[name.name='dangerouslySetInnerHTML']",
          message:
            "不可使用 dangerouslySetInnerHTML（NFR-SEC-2）：不可信的文字一律以文字節點輸出。",
        },
      ],
      "i18next/no-literal-string": [
        "error",
        {
          mode: "jsx-only",
          "jsx-attributes": {
            exclude: [
              "className",
              "style",
              "type",
              "key",
              "id",
              "width",
              "height",
              "to",
              "href",
              "variant",
              "size",
              "name",
              "autoComplete",
              "role",
              "lang",
              "side",
              "status",
              "rel",
              "method",
              "inputMode",
              "viewBox",
              "d",
              "fill",
              "stroke",
              "tone",
              "kind",
              "swipeDirection",
              "category",
              "htmlFor",
              "data-.*",
              "aria-hidden",
              "aria-live",
              "aria-current",
              "aria-invalid",
              "aria-describedby",
              "aria-labelledby",
              "aria-controls",
              // UI-3a：事件處理器裡的字串是程式用的（欄位路徑、列舉值），不是顯示的文字
              "on[A-Z].*",
              "form",
              "accept",
              "list",
              "stage",
              "path",
            ],
          },
        },
      ],
    },
  },
  {
    // 只有 API client 與 SSE 串流允許直接呼叫原生 fetch。
    files: ["src/api/client.ts", "src/events/stream.ts"],
    rules: { "no-restricted-globals": "off" },
  },
  {
    // web/shared 必須保持獨立，不可反向匯入 client 或 hub。
    files: ["../shared/src/**/*.{ts,tsx}"],
    rules: {
      "no-restricted-imports": [
        "error",
        {
          patterns: [
            {
              group: ["**/client/**", "**/hub/**"],
              message: "web/shared 不可反向匯入 web/client 或 web/hub。",
            },
          ],
        },
      ],
    },
  },
  {
    // 測試與設定檔不受 i18n、fetch 邊界與 BodyInit 字串化測試慣例限制。
    files: ["**/*.test.{ts,tsx}", "src/test/**", "*.config.{js,ts}", "scripts/**"],
    rules: {
      "@typescript-eslint/no-base-to-string": "off",
      "i18next/no-literal-string": "off",
      "no-restricted-globals": "off",
    },
  },
  {
    files: ["scripts/**/*.mjs", "*.config.js"],
    languageOptions: { globals: globals.node },
  },
  {
    // 瀏覽器 e2e（Playwright）：在 Node 執行，測試裡的字串不是 UI 文字。
    files: ["e2e/**/*.ts", "playwright.config.ts"],
    languageOptions: { globals: { ...globals.node, ...globals.browser } },
    // Playwright 的 fixture 慣例：沒有依賴時寫 `async ({}, use) =>`，`use` 不是 React hook。
    rules: {
      "i18next/no-literal-string": "off",
      "no-empty-pattern": "off",
      "no-restricted-globals": "off",
      "react-hooks/rules-of-hooks": "off",
    },
  },
);
