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
