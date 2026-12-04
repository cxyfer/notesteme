// ASS 樣式預覽 API 封裝與共用錯誤訊息解析（供 AssStylePreview 與 BuiltinCompare 共用）。
import type { TFunction } from "i18next";

import { requestBlobWithHeaders, type BodyOf } from "./client";
import { describeError } from "./describeError";
import { isApiError } from "./errors";

export type PreviewBackground = "dark" | "light" | "contrast";
export type PreviewAspect = "16:9" | "9:16" | "4:3" | "21:9";
export type PreviewSampleMode = "bilingual" | "single";
export type PreviewSourceMode = "sample" | "media";
export type PreviewFrameSource = "frame" | "canvas" | "unknown";
export type PreviewCaptionSource = "item" | "sample" | "unknown";

export const PREVIEW_BACKGROUNDS: readonly PreviewBackground[] = ["dark", "light", "contrast"];
export const PREVIEW_ASPECTS: readonly PreviewAspect[] = ["16:9", "9:16", "4:3", "21:9"];
export const PREVIEW_SAMPLE_MODES: readonly PreviewSampleMode[] = ["bilingual", "single"];

export type PreviewAssStyleBody = BodyOf<"/api/ass-styles/preview", "post">;

export interface AssStylePreviewResponse {
  blob: Blob;
  frameSource: PreviewFrameSource;
  captionSource: PreviewCaptionSource;
}

function parseFrameSource(raw: string | null): PreviewFrameSource {
  if (raw === "frame" || raw === "canvas") return raw;
  return "unknown";
}

function parseCaptionSource(raw: string | null): PreviewCaptionSource {
  if (raw === "item" || raw === "sample") return raw;
  return "unknown";
}

/** 清理請求本體：省略空字串與預設 enum 值，避免 Huma optional enum 收到 "" 回 422。 */
export function buildPreviewRequestBody(input: PreviewAssStyleBody): PreviewAssStyleBody {
  const out: PreviewAssStyleBody = {};
  if (input.style) out.style = input.style;
  if (input.item) out.item = input.item;
  if (input.at?.trim()) out.at = input.at.trim();
  if (input.lang) out.lang = input.lang;
  if (input.source_lang) out.source_lang = input.source_lang;
  if (input.patch) out.patch = input.patch;
  if (input.background && input.background !== "dark") out.background = input.background;
  if (input.aspect && input.aspect !== "16:9") out.aspect = input.aspect;
  if (input.sample_mode && input.sample_mode !== "bilingual") out.sample_mode = input.sample_mode;
  if (input.sample_text) {
    const translation = input.sample_text.translation || undefined;
    const primary = input.sample_text.primary || undefined;
    if (translation || primary) {
      out.sample_text = {
        ...(translation ? { translation } : {}),
        ...(primary ? { primary } : {}),
      };
    }
  }
  return out;
}

/** 呼叫 POST /api/ass-styles/preview，回傳 PNG Blob 與畫面／字幕來源標頭。 */
export async function previewAssStyle(
  body: PreviewAssStyleBody,
  signal?: AbortSignal,
): Promise<AssStylePreviewResponse> {
  const { blob, headers } = await requestBlobWithHeaders("POST", "/api/ass-styles/preview", {
    body: buildPreviewRequestBody(body),
    signal,
  });
  return {
    blob,
    frameSource: parseFrameSource(headers.get("X-Notesteme-Preview-Source")),
    captionSource: parseCaptionSource(headers.get("X-Notesteme-Preview-Captions")),
  };
}

/**
 * 預覽專用錯誤說明：403 與 501/502（upstream_failed / not_implemented）優先呈現後端已在地化且淨化後的訊息，
 * 避免上游 502 套用通用 yt-dlp 提示。
 */
export function previewErrorReason(t: TFunction, err: unknown): string {
  if (isApiError(err)) {
    const msg = err.message.trim();
    if (err.status === 403 && msg) return msg;
    if (
      (err.status === 501 || err.status === 502) &&
      (err.code === "upstream_failed" || err.code === "not_implemented") &&
      msg
    ) {
      return msg;
    }
  }
  return describeError(t, err);
}

/** 判斷錯誤是否為伺服器無法渲染（HTTP 501 / 502，含代理 502），供前端啟用瀏覽器近似預覽降級。 */
export function isRendererUnavailableError(err: unknown): boolean {
  return isApiError(err) && (err.status === 501 || err.status === 502);
}

export const MAX_PREVIEW_SAMPLE_RUNES = 200;
export const MAX_PREVIEW_SAMPLE_LINES = 3;

/** 與後端 NormalizePreviewSampleText 對齊的規範化前處理：統一換行並移除控制字元（保留 \n）與 unicode.Cf。 */
export function normalizeSampleForCheck(raw: string): string {
  const unified = raw.replace(/\r\n/g, "\n").replace(/[\r\u2028\u2029]/g, "\n");
  return Array.from(unified)
    .filter((ch) => {
      if (ch === "\n") return true;
      const cp = ch.codePointAt(0) ?? 0;
      if (cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) return false;
      if (/\p{Cf}/u.test(ch)) return false;
      return true;
    })
    .join("");
}

/** 檢查自訂範例文字是否超過 200 Unicode 碼點或 3 行上限。 */
export function isSampleTextInvalid(raw: string): boolean {
  if (!raw) return false;
  const norm = normalizeSampleForCheck(raw);
  if (Array.from(norm).length > MAX_PREVIEW_SAMPLE_RUNES) return true;
  if (norm.split("\n").length > MAX_PREVIEW_SAMPLE_LINES) return true;
  return false;
}

/**
 * 清理自訂範例文字供近似預覽使用（與後端 NormalizePreviewSampleText 一致）：
 * 超過長度／行數上限或清理後為空時回傳空字串（退回預設語言範例句）。
 */
export function cleanSampleText(raw: string | undefined): string {
  if (!raw) return "";
  const norm = normalizeSampleForCheck(raw);
  if (Array.from(norm).length > MAX_PREVIEW_SAMPLE_RUNES) return "";
  if (norm.split("\n").length > MAX_PREVIEW_SAMPLE_LINES) return "";
  const kept = norm
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line.length > 0);
  return kept.join("\n");
}
