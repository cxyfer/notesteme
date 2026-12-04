// 伺服器無法渲染（501/502）時的瀏覽器近似預覽降級元件：
// 以 PlayResY=1080 等比縮放（100cqh）近似呈現字型、字級、顏色、描邊／陰影／底框與雙語版面，
// 絕不渲染 <img>，內層模擬文字畫布設 aria-hidden="true" 以免干擾 axe 對比判定。
import type { CSSProperties, ReactElement } from "react";
import { useTranslation } from "react-i18next";

import type { PreviewBackground, PreviewSampleMode } from "../api/assPreview";
import {
  isColor,
  type Layout,
  type Line,
  type Style,
  type StylePatch,
} from "../pages/styles/styleModel";

export interface AssStyleApproxPreviewProps {
  styleName: string;
  styleData: Style;
  patch?: StylePatch;
  background: PreviewBackground;
  lang?: string;
  sourceLang?: string;
  sampleMode: PreviewSampleMode;
  sampleTranslation?: string;
  samplePrimary?: string;
}

type SampleLangKey = "zh-Hant" | "zh-Hans" | "ja" | "ko" | "en";

const APPROX_SAMPLES: Record<SampleLangKey, { main: string; orig: string }> = {
  "zh-Hant": {
    main: "字幕樣式預覽：這是一段範例字幕。",
    orig: "原文範例：這是一段對應的原始字幕。",
  },
  "zh-Hans": {
    main: "字幕样式预览：这是一段示例字幕。",
    orig: "原文示例：这是一段对应的原始字幕。",
  },
  ja: {
    main: "字幕スタイルのプレビュー：サンプル字幕です。",
    orig: "原文サンプル：対応する元の字幕です。",
  },
  ko: {
    main: "자막 스타일 미리보기: 샘플 자막입니다.",
    orig: "원문 샘플: 대응하는 원본 자막입니다.",
  },
  en: {
    main: "Subtitle style preview: a sample translation line.",
    orig: "Subtitle style preview: a sample original line.",
  },
};

function sampleLangKey(lang: string): SampleLangKey {
  const raw = lang.trim().toLowerCase().replace(/_/g, "-");
  if (!raw) return "en";
  const parts = raw.split("-");
  const primary = parts[0] ?? "";
  if (primary === "yue") return "zh-Hant";
  if (primary === "zh") {
    if (
      parts.includes("yue") ||
      parts.includes("hant") ||
      parts.includes("tw") ||
      parts.includes("hk") ||
      parts.includes("mo")
    ) {
      return "zh-Hant";
    }
    return "zh-Hans";
  }
  if (primary === "ja") return "ja";
  if (primary === "ko") return "ko";
  return "en";
}

/** 依語言回傳與後端 assstyle.FontFor 對齊的預設字型名稱。 */
export function defaultFontFor(lang: string): string {
  switch (sampleLangKey(lang)) {
    case "zh-Hant":
      return "Noto Sans CJK TC";
    case "zh-Hans":
      return "Noto Sans CJK SC";
    case "ja":
      return "Noto Sans CJK JP";
    case "ko":
      return "Noto Sans CJK KR";
    default:
      return "Noto Sans";
  }
}

function resolveLineFont(
  key: "primary" | "translation",
  styleData: Style,
  patch: StylePatch | undefined,
  effectiveLang: string,
): string {
  const patchFont = patch?.[key]?.font;
  if (patchFont !== undefined) {
    return patchFont.trim() ? patchFont.trim() : defaultFontFor(effectiveLang);
  }
  const isAuto =
    key === "primary" ? !!styleData.primary_font_auto : !!styleData.translation_font_auto;
  if (isAuto) {
    return defaultFontFor(effectiveLang);
  }
  return styleData[key].font || defaultFontFor(effectiveLang);
}

function safeColor(value: string | undefined, fallback: string): string {
  return value && isColor(value) ? value : fallback;
}

function safeFontFamily(font: string): string {
  const cleaned = font.replace(/["\\;\n\r]/g, "").trim();
  return cleaned ? `"${cleaned}", sans-serif` : "sans-serif";
}

function mergeLine(base: Line, patch: StylePatch["primary"] | undefined): Line {
  if (!patch) return base;
  return {
    font: patch.font !== undefined ? patch.font : base.font,
    size: patch.size !== undefined && Number.isFinite(patch.size) ? patch.size : base.size,
    color: patch.color !== undefined ? patch.color : base.color,
    outline_color: patch.outline_color !== undefined ? patch.outline_color : base.outline_color,
    outline:
      patch.outline !== undefined && Number.isFinite(patch.outline) ? patch.outline : base.outline,
    back_color: patch.back_color !== undefined ? patch.back_color : base.back_color,
    shadow:
      patch.shadow !== undefined && Number.isFinite(patch.shadow) ? patch.shadow : base.shadow,
    bold: patch.bold !== undefined ? patch.bold : base.bold,
  };
}

function mergeLayout(base: Layout, patch: StylePatch["layout"] | undefined): Layout {
  if (!patch) return base;
  return {
    show: patch.show ?? base.show,
    order: patch.order ?? base.order,
    translation_at: patch.translation_at ?? base.translation_at,
    alignment: patch.alignment ?? base.alignment,
    margin_v:
      patch.margin_v !== undefined && Number.isFinite(patch.margin_v)
        ? patch.margin_v
        : base.margin_v,
    border_style: patch.border_style ?? base.border_style,
  };
}

function alignmentStyles(alignment: number): {
  justifyContent: CSSProperties["justifyContent"];
  alignItems: CSSProperties["alignItems"];
  textAlign: CSSProperties["textAlign"];
} {
  // 數字鍵盤 1-3 下、4-6 中、7-9 上；1/4/7 左、2/5/8 中、3/6/9 右
  const a = alignment >= 1 && alignment <= 9 ? alignment : 2;
  const justifyContent: CSSProperties["justifyContent"] =
    a >= 7 ? "flex-start" : a >= 4 ? "center" : "flex-end";
  const col = (a - 1) % 3;
  const alignItems: CSSProperties["alignItems"] =
    col === 0 ? "flex-start" : col === 2 ? "flex-end" : "center";
  const textAlign: CSSProperties["textAlign"] = col === 0 ? "left" : col === 2 ? "right" : "center";
  return { justifyContent, alignItems, textAlign };
}

function lineCss(line: Line, font: string, borderStyle: number): CSSProperties {
  const size = Math.min(Math.max(line.size || 40, 1), 400);
  const outline = Math.min(Math.max(line.outline ?? 0, 0), 50);
  const shadow = Math.min(Math.max(line.shadow ?? 0, 0), 50);
  const color = safeColor(line.color, "#FFFFFF");
  const outlineColor = safeColor(line.outline_color, "#000000");
  const backColor = safeColor(line.back_color, "#00000080");

  const base: CSSProperties = {
    fontFamily: safeFontFamily(font),
    fontSize: `calc(${size} * 100cqh / 1080)`,
    lineHeight: 1.25,
    color,
    fontWeight: line.bold ? 700 : 400,
    whiteSpace: "pre-wrap",
    maxWidth: "90%",
    overflowWrap: "anywhere",
  };

  if (borderStyle === 3) {
    // BorderStyle=3（不透明底框）：底框色在 ASS 中由 OutlineColour 決定
    return {
      ...base,
      backgroundColor: safeColor(line.outline_color, "#000000B3"),
      padding: `calc(${outline} * 100cqh / 1080) calc(${Math.max(outline * 1.5, 4)} * 100cqh / 1080)`,
      borderRadius: "2px",
    };
  }

  const shadows: string[] = [];
  if (outline > 0) {
    const o = `calc(${outline} * 100cqh / 1080)`;
    const no = `calc(${-outline} * 100cqh / 1080)`;
    shadows.push(
      `${o} 0 0 ${outlineColor}`,
      `${no} 0 0 ${outlineColor}`,
      `0 ${o} 0 ${outlineColor}`,
      `0 ${no} 0 ${outlineColor}`,
    );
  }
  if (shadow > 0) {
    const s = `calc(${shadow} * 100cqh / 1080)`;
    shadows.push(`${s} ${s} 0 ${backColor}`);
  }
  return {
    ...base,
    textShadow: shadows.length ? shadows.join(", ") : undefined,
  };
}

export function AssStyleApproxPreview({
  styleName,
  styleData,
  patch,
  background,
  lang,
  sourceLang,
  sampleMode,
  sampleTranslation,
  samplePrimary,
}: AssStyleApproxPreviewProps) {
  const { t } = useTranslation();
  const layout = mergeLayout(styleData.layout, patch?.layout);
  const primaryLine = mergeLine(styleData.primary, patch?.primary);
  const translationLine = mergeLine(styleData.translation, patch?.translation);

  const isSingle = sampleMode === "single";
  const singleEffLang =
    layout.show === "primary"
      ? sourceLang?.trim() || lang?.trim() || "en"
      : lang?.trim() || sourceLang?.trim() || "zh-Hant";
  const mainLang = isSingle ? singleEffLang : lang?.trim() || "zh-Hant";
  const origLang = isSingle ? singleEffLang : sourceLang?.trim() || "en";

  const translationFont = resolveLineFont("translation", styleData, patch, mainLang);
  const primaryFont = resolveLineFont("primary", styleData, patch, origLang);

  const mainText = sampleTranslation?.trim() || APPROX_SAMPLES[sampleLangKey(mainLang)].main;
  const origText = isSingle
    ? ""
    : samplePrimary?.trim() || APPROX_SAMPLES[sampleLangKey(origLang)].orig;

  const marginV = Math.min(Math.max(layout.margin_v ?? 48, 0), 1080);
  const marginExpr = `calc(${marginV} * 100cqh / 1080)`;
  const align = alignmentStyles(layout.alignment);

  const translationEl = (
    <span
      key="translation"
      className="style-preview__approx-line"
      data-approx-line="translation"
      data-approx-font={translationFont}
      style={lineCss(translationLine, translationFont, layout.border_style)}
    >
      {mainText}
    </span>
  );
  const primaryEl = (
    <span
      key="primary"
      className="style-preview__approx-line"
      data-approx-line="primary"
      data-approx-font={primaryFont}
      style={lineCss(primaryLine, primaryFont, layout.border_style)}
    >
      {isSingle ? mainText : origText}
    </span>
  );

  const splitTop = !isSingle && layout.show === "both" && layout.translation_at === "top";
  let lines: ReactElement[];
  if (isSingle) {
    lines = layout.show === "primary" ? [primaryEl] : [translationEl];
  } else if (layout.show === "translation") {
    lines = [translationEl];
  } else if (layout.show === "primary") {
    lines = [primaryEl];
  } else if (layout.order === "primary-first") {
    lines = [primaryEl, translationEl];
  } else {
    lines = [translationEl, primaryEl];
  }

  return (
    <div
      className={`style-preview__approx style-preview__approx--${background}`}
      role="region"
      aria-label={t("styles.previewApproxLabel", { name: styleName })}
      data-approx-preview="true"
    >
      <div
        className="style-preview__approx-stage"
        aria-hidden="true"
        style={{
          paddingBlock: marginExpr,
          paddingInline: "5%",
          justifyContent: splitTop ? "space-between" : align.justifyContent,
          alignItems: align.alignItems,
          textAlign: align.textAlign,
        }}
      >
        {splitTop ? (
          <>
            <div className="style-preview__approx-group">{translationEl}</div>
            <div className="style-preview__approx-group">{primaryEl}</div>
          </>
        ) : (
          <div className="style-preview__approx-group">{lines}</div>
        )}
      </div>
    </div>
  );
}
