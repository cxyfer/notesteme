// 共用 ASS 字幕樣式預覽元件（Issue #51）：
// - 預設使用合成範例畫布（無影片亦可即時預覽）；可切換真實媒體影格與時間點。
// - 以單調序號 ownedUrlsRef + commit 後 settledSeq 精準回收 Object URL（零洩漏、不提前撤銷、相容 StrictMode）。
// - 501/502 無法渲染且持有 styleData 時顯示明確標示的瀏覽器近似預覽，並將 <ErrorCallout> 置於預覽框外部。
import { useEffect, useId, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  isRendererUnavailableError,
  PREVIEW_ASPECTS,
  PREVIEW_BACKGROUNDS,
  PREVIEW_SAMPLE_MODES,
  previewAssStyle,
  previewErrorReason,
  type PreviewAspect,
  type PreviewBackground,
  type PreviewCaptionSource,
  type PreviewFrameSource,
  type PreviewSampleMode,
  type PreviewSourceMode,
} from "../api/assPreview";
import { LANG_OPTIONS, type Style, type StylePatch } from "../pages/styles/styleModel";
import { AssStyleApproxPreview } from "./AssStyleApproxPreview";
import { Button } from "./Button";
import { ErrorCallout } from "./ErrorCallout";
import { ItemPicker } from "./ItemPicker";
import { SelectField } from "./SelectField";
import { Spinner } from "./Spinner";
import { TextField } from "./TextField";

export const PREVIEW_DEBOUNCE_MS = 300;
const MAX_SAMPLE_RUNES = 200;
const MAX_SAMPLE_LINES = 3;

export interface PreviewOptionsState {
  sourceMode: PreviewSourceMode;
  item: string;
  at: string;
  lang: string;
  sourceLang: string;
  background: PreviewBackground;
  aspect: PreviewAspect;
  sampleMode: PreviewSampleMode;
  sampleTranslation: string;
  samplePrimary: string;
}

export interface AssStylePreviewProps {
  /** 要預覽的樣式名稱 */
  style: string;
  /** 未儲存的草稿修改（StyleEditorPage 或其放大彈窗傳入） */
  patch?: StylePatch;
  /** 已載入的樣式定義（含 primary_font_auto / translation_font_auto，供 501/502 近似預覽使用） */
  styleData?: Style;
  /** 受控語言（StyleEditorPage 外部控制時傳入；傳入後以受控為準） */
  lang?: string;
  sourceLang?: string;
  /** 初始預覽控制狀態快照 */
  initialState?: Partial<PreviewOptionsState>;
  /** 切換至範例畫布且未手動改語言時的偏好預設語言 */
  sampleDefaultLang?: string;
  sampleDefaultSourceLang?: string;
  /** 表單驗證有錯時暫停送出請求（保留既有顯示圖並提示修正） */
  disabled?: boolean;
  /** 是否顯示元件內部語言選擇器（StyleEditorPage 為 false；Modal 內為 true） */
  showLangControls?: boolean;
  /** 是否顯示 <h2> 標題（內嵌為 true；Modal 內為 false） */
  showHeading?: boolean;
  /** 顯示「放大預覽」按鈕並回傳當前完整 PreviewOptionsState */
  onExpand?: (state: PreviewOptionsState) => void;
  /** 是否允許展開自訂範例文字；預設 true */
  allowCustomText?: boolean;
}

interface DisplayState {
  url: string;
  urlSeq: number;
  alt: string;
  frameSource: PreviewFrameSource;
  captionSource: PreviewCaptionSource;
  aspect: PreviewAspect;
}

/** 與後端 NormalizePreviewSampleText 對齊的規範化檢查（不含最終空行折疊，先檢查字元數與行數）。 */
function normalizeSampleForCheck(raw: string): string {
  const unified = raw.replace(/\r\n/g, "\n").replace(/[\r\u2028\u2029]/g, "\n");
  // 移除除了 \n 以外的 ASCII 控制字元與 Unicode Cf 格式字元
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

function isSampleTextInvalid(raw: string): boolean {
  if (!raw) return false;
  const norm = normalizeSampleForCheck(raw);
  if (Array.from(norm).length > MAX_SAMPLE_RUNES) return true;
  if (norm.split("\n").length > MAX_SAMPLE_LINES) return true;
  return false;
}

export function AssStylePreview({
  style,
  patch,
  styleData,
  lang: langProp,
  sourceLang: sourceLangProp,
  initialState,
  sampleDefaultLang,
  sampleDefaultSourceLang,
  disabled = false,
  showLangControls = false,
  showHeading = true,
  onExpand,
  allowCustomText = true,
}: AssStylePreviewProps) {
  const { t } = useTranslation();
  const titleId = useId();
  const transTextId = useId();
  const primTextId = useId();

  const [sourceMode, setSourceMode] = useState<PreviewSourceMode>(
    initialState?.sourceMode ?? (initialState?.item ? "media" : "sample"),
  );
  const [item, setItem] = useState(initialState?.item ?? "");
  const [at, setAt] = useState(initialState?.at ?? "");
  // 將「使用者手動覆寫語言」與「範例畫布預設偏好 sampleDefaultLang」分開：
  // null 代表使用者尚未手動選擇，在 media → sample → media 切換時不會把 sampleDefaultLang 帶進媒體請求。
  const [userLang, setUserLang] = useState<string | null>(() =>
    initialState?.lang ? initialState.lang : null,
  );
  const [userSourceLang, setUserSourceLang] = useState<string | null>(() =>
    initialState?.sourceLang ? initialState.sourceLang : null,
  );
  const [background, setBackground] = useState<PreviewBackground>(
    initialState?.background ?? "dark",
  );
  const [aspect, setAspect] = useState<PreviewAspect>(initialState?.aspect ?? "16:9");
  const [sampleMode, setSampleMode] = useState<PreviewSampleMode>(
    initialState?.sampleMode ?? "bilingual",
  );

  // 自訂範例文字：textarea 保留原始輸入不干擾 IME 組字，committed 值於組字結束後才參與驗證與請求。
  const [rawTranslation, setRawTranslation] = useState(initialState?.sampleTranslation ?? "");
  const [rawPrimary, setRawPrimary] = useState(initialState?.samplePrimary ?? "");
  const [committedTranslation, setCommittedTranslation] = useState(
    initialState?.sampleTranslation ?? "",
  );
  const [committedPrimary, setCommittedPrimary] = useState(initialState?.samplePrimary ?? "");
  const composingTransRef = useRef(false);
  const composingPrimRef = useRef(false);

  const effectiveLang =
    langProp !== undefined
      ? langProp
      : userLang !== null
        ? userLang
        : sourceMode === "sample"
          ? (sampleDefaultLang ?? "")
          : "";
  const effectiveSourceLang =
    sourceLangProp !== undefined
      ? sourceLangProp
      : userSourceLang !== null
        ? userSourceLang
        : sourceMode === "sample"
          ? (sampleDefaultSourceLang ?? "")
          : "";

  const sampleTransInvalid = isSampleTextInvalid(committedTranslation);
  const samplePrimInvalid = isSampleTextInvalid(committedPrimary);
  const hasSampleError = sampleTransInvalid || samplePrimInvalid;

  const isMediaWithItem = sourceMode === "media" && item.trim() !== "";
  const renderedAspect: PreviewAspect = isMediaWithItem ? "16:9" : aspect;

  const requestBody = useMemo(() => {
    const sampleText =
      !isMediaWithItem && (committedTranslation || committedPrimary)
        ? {
            ...(committedTranslation ? { translation: committedTranslation } : {}),
            ...(committedPrimary ? { primary: committedPrimary } : {}),
          }
        : undefined;
    return {
      style,
      item: isMediaWithItem ? item : undefined,
      at: isMediaWithItem && at.trim() ? at.trim() : undefined,
      lang: effectiveLang || undefined,
      source_lang: effectiveSourceLang || undefined,
      patch,
      background,
      aspect: isMediaWithItem ? undefined : aspect,
      sample_mode: sampleMode,
      sample_text: sampleText,
    };
  }, [
    style,
    isMediaWithItem,
    item,
    at,
    effectiveLang,
    effectiveSourceLang,
    patch,
    background,
    aspect,
    sampleMode,
    committedTranslation,
    committedPrimary,
  ]);

  const requestKey = JSON.stringify(requestBody);
  const canRequest = !disabled && !hasSampleError;

  const [display, setDisplay] = useState<DisplayState | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [settledKey, setSettledKey] = useState<string | null>(null);
  const [settledSeq, setSettledSeq] = useState(0);
  const loading = canRequest && settledKey !== requestKey;

  // 登記所有本元件建立但尚未撤銷的 URL 與其單調建立序號 seq
  const genRef = useRef(0);
  const urlSeqRef = useRef(0);
  const ownedUrlsRef = useRef<Map<string, number>>(new Map());
  const mountedRef = useRef(true);
  const hasSettledRef = useRef(false);

  const revokeOwned = (u: string) => {
    if (ownedUrlsRef.current.delete(u)) URL.revokeObjectURL(u);
  };

  // 1) 每次 React commit 後（圖片替換、清圖錯誤、或較新更新批次覆蓋尚未 commit 的舊更新）：
  //    凡 seq < settledSeq 且非當前 DOM 顯示中的 committedUrl，皆已確定不會再被顯示，立即回收。
  const committedUrl = display?.url;
  useEffect(() => {
    for (const [u, seq] of ownedUrlsRef.current) {
      if (seq < settledSeq && u !== committedUrl) {
        revokeOwned(u);
      }
    }
  }, [committedUrl, settledSeq]);

  // 2) 元件／Modal 卸載兜底：回收當前 committedUrl 與所有來不及 commit 的待處理 URL
  useEffect(() => {
    const ownedUrls = ownedUrlsRef.current;
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      for (const u of ownedUrls.keys()) URL.revokeObjectURL(u);
      ownedUrls.clear();
    };
  }, []);

  useEffect(() => {
    if (!canRequest) return;
    const gen = ++genRef.current;
    const ctrl = new AbortController();
    const delay = hasSettledRef.current ? PREVIEW_DEBOUNCE_MS : 0;
    const altText = isMediaWithItem
      ? t("styles.previewAlt", { name: style, at: at.trim() || "00:00" })
      : t("styles.previewSampleAlt", { name: style });
    const h = setTimeout(() => {
      previewAssStyle(requestBody, ctrl.signal)
        .then((res) => {
          if (ctrl.signal.aborted || gen !== genRef.current || !mountedRef.current) return;
          hasSettledRef.current = true;
          const nextUrl = URL.createObjectURL(res.blob);
          const nextSeq = ++urlSeqRef.current;
          ownedUrlsRef.current.set(nextUrl, nextSeq);
          setDisplay({
            url: nextUrl,
            urlSeq: nextSeq,
            alt: altText,
            frameSource: res.frameSource,
            captionSource: res.captionSource,
            aspect: renderedAspect,
          });
          setSettledSeq(nextSeq);
          setSettledKey(requestKey);
          setError(null);
        })
        .catch((e: unknown) => {
          if (ctrl.signal.aborted || gen !== genRef.current || !mountedRef.current) return;
          if (e instanceof DOMException && e.name === "AbortError") return;
          hasSettledRef.current = true;
          const errSeq = ++urlSeqRef.current;
          setDisplay(null);
          setSettledSeq(errSeq);
          setSettledKey(requestKey);
          setError(e);
        });
    }, delay);
    return () => {
      clearTimeout(h);
      ctrl.abort();
    };
    // requestKey 涵蓋 requestBody 與所有影響請求的輸入
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [requestKey, canRequest]);

  const showApprox = !!error && isRendererUnavailableError(error) && !!styleData;
  const showBgControl = !isMediaWithItem || (isMediaWithItem && display?.frameSource === "canvas");
  const mediaFallbackNote = (() => {
    if (sourceMode !== "media" || error) return null;
    if (!item.trim()) return t("styles.previewMediaUnpickedHint");
    if (display?.frameSource === "canvas" && display.captionSource === "item") {
      return t("styles.previewCanvasFallbackNote");
    }
    if (display?.frameSource === "frame" && display.captionSource === "sample") {
      return t("styles.previewSampleCaptionsNote");
    }
    if (display?.frameSource === "canvas" && display.captionSource === "sample") {
      return t("styles.previewCanvasAndSampleNote");
    }
    return null;
  })();

  const frameAspect = showApprox ? renderedAspect : (display?.aspect ?? renderedAspect);
  const frameClass = [
    "style-preview__frame",
    `style-preview__frame--aspect-${frameAspect.replace(":", "-")}`,
    showApprox ? "style-preview__frame--approx" : "",
  ]
    .filter(Boolean)
    .join(" ");

  function currentSnapshot(): PreviewOptionsState {
    return {
      sourceMode,
      item,
      at,
      lang: effectiveLang,
      sourceLang: effectiveSourceLang,
      background,
      aspect,
      sampleMode,
      sampleTranslation: committedTranslation,
      samplePrimary: committedPrimary,
    };
  }

  return (
    <section
      className="style-preview"
      {...(showHeading ? { "aria-labelledby": titleId } : { "aria-label": t("styles.preview") })}
    >
      {(showHeading || onExpand) && (
        <div className="style-preview__head">
          {showHeading && (
            <h2 id={titleId} className="tune-section__title">
              {t("styles.preview")}
            </h2>
          )}
          {onExpand && (
            <Button variant="text" onClick={() => onExpand(currentSnapshot())}>
              {t("styles.previewExpand")}
            </Button>
          )}
        </div>
      )}

      {showApprox && (
        <div className="style-preview__approx-bar" role="status">
          <strong>{t("styles.previewApproxBadge")}</strong>
          {sourceMode === "media" && (
            <span className="secondary">{t("styles.previewApproxSampleNote")}</span>
          )}
        </div>
      )}

      <div className={frameClass} aria-live="polite" aria-busy={loading}>
        {showApprox && styleData ? (
          <AssStyleApproxPreview
            styleName={style}
            styleData={styleData}
            patch={patch}
            background={background}
            lang={effectiveLang}
            sourceLang={effectiveSourceLang}
            sampleMode={sampleMode}
            sampleTranslation={committedTranslation}
            samplePrimary={committedPrimary}
          />
        ) : display ? (
          <img className="style-preview__img" src={display.url} alt={display.alt} />
        ) : loading ? (
          <Spinner label={t("styles.previewLoading")} showLabel />
        ) : (
          <p className="style-preview__empty secondary">
            {disabled ? t("styles.previewFixFields") : t("styles.previewLoading")}
          </p>
        )}
      </div>

      {disabled && <p className="style-preview__note secondary">{t("styles.previewFixFields")}</p>}
      {mediaFallbackNote && <p className="style-preview__note secondary">{mediaFallbackNote}</p>}

      {error != null && (
        <div className="style-preview__error">
          <ErrorCallout
            error={error}
            live={false}
            message={t("styles.previewUnavailable", { reason: previewErrorReason(t, error) })}
          />
        </div>
      )}

      <div className="style-preview__toolbar">
        <div className="style-preview__group" role="group" aria-label={t("styles.previewSource")}>
          <Button
            variant={sourceMode === "sample" ? "primary" : "outline"}
            aria-pressed={sourceMode === "sample"}
            onClick={() => setSourceMode("sample")}
          >
            {t("styles.previewSourceSample")}
          </Button>
          <Button
            variant={sourceMode === "media" ? "primary" : "outline"}
            aria-pressed={sourceMode === "media"}
            onClick={() => setSourceMode("media")}
          >
            {t("styles.previewSourceMedia")}
          </Button>
        </div>

        {showBgControl && (
          <div
            className="style-preview__group"
            role="group"
            aria-label={t("styles.previewBackground")}
          >
            {PREVIEW_BACKGROUNDS.map((bg) => (
              <Button
                key={bg}
                variant={background === bg ? "primary" : "outline"}
                aria-pressed={background === bg}
                onClick={() => setBackground(bg)}
              >
                {t(`styles.previewBg.${bg}`)}
              </Button>
            ))}
          </div>
        )}

        {!isMediaWithItem && (
          <div className="style-preview__group" role="group" aria-label={t("styles.previewAspect")}>
            {PREVIEW_ASPECTS.map((a) => (
              <Button
                key={a}
                variant={aspect === a ? "primary" : "outline"}
                aria-pressed={aspect === a}
                onClick={() => setAspect(a)}
              >
                {a}
              </Button>
            ))}
          </div>
        )}

        {!isMediaWithItem && (
          <div
            className="style-preview__group"
            role="group"
            aria-label={t("styles.previewSampleMode")}
          >
            {PREVIEW_SAMPLE_MODES.map((m) => (
              <Button
                key={m}
                variant={sampleMode === m ? "primary" : "outline"}
                aria-pressed={sampleMode === m}
                onClick={() => setSampleMode(m)}
              >
                {t(`styles.previewMode.${m}`)}
              </Button>
            ))}
          </div>
        )}
      </div>

      {showLangControls && (
        <div className="style-preview__controls">
          <SelectField
            label={t("styles.targetLang")}
            value={effectiveLang}
            onChange={(e) => setUserLang(e.target.value)}
            options={[
              ...LANG_OPTIONS.map((l) => ({
                value: l,
                label: t(`styles.lang.${l || "none"}`),
              })),
              ...(effectiveLang && !(LANG_OPTIONS as readonly string[]).includes(effectiveLang)
                ? [{ value: effectiveLang, label: effectiveLang }]
                : []),
            ]}
          />
          <SelectField
            label={t("styles.sourceLang")}
            value={effectiveSourceLang}
            onChange={(e) => setUserSourceLang(e.target.value)}
            options={[
              ...LANG_OPTIONS.map((l) => ({
                value: l,
                label: t(`styles.lang.${l || "none"}`),
              })),
              ...(effectiveSourceLang &&
              !(LANG_OPTIONS as readonly string[]).includes(effectiveSourceLang)
                ? [{ value: effectiveSourceLang, label: effectiveSourceLang }]
                : []),
            ]}
          />
        </div>
      )}

      {sourceMode === "media" && (
        <div className="style-preview__controls">
          <ItemPicker value={item} onChange={setItem} />
          <TextField
            label={t("styles.previewAt")}
            value={at}
            onChange={(e) => setAt(e.target.value)}
            placeholder="06:25"
            hint={t("styles.previewAtHint")}
            inputMode="numeric"
          />
        </div>
      )}

      {allowCustomText && !isMediaWithItem && (
        <details className="style-preview__custom">
          <summary className="style-preview__custom-summary">
            {t("styles.previewCustomText")}
          </summary>
          <div className="style-preview__custom-fields">
            <div className="field">
              <label className="field__label" htmlFor={transTextId}>
                {t("styles.previewSampleTranslation")}
              </label>
              <textarea
                id={transTextId}
                className="field__input style-preview__textarea"
                rows={2}
                value={rawTranslation}
                placeholder={t("styles.previewSamplePlaceholder")}
                aria-invalid={sampleTransInvalid || undefined}
                onCompositionStart={() => {
                  composingTransRef.current = true;
                }}
                onCompositionEnd={(e) => {
                  composingTransRef.current = false;
                  setCommittedTranslation(e.currentTarget.value);
                }}
                onChange={(e) => {
                  const val = e.target.value;
                  setRawTranslation(val);
                  if (!composingTransRef.current) setCommittedTranslation(val);
                }}
              />
              {sampleTransInvalid ? (
                <p className="field__error" role="alert">
                  {t("styles.fieldError.sampleText")}
                </p>
              ) : (
                <p className="field__hint">{t("styles.previewSampleHint")}</p>
              )}
            </div>

            {sampleMode === "bilingual" && (
              <div className="field">
                <label className="field__label" htmlFor={primTextId}>
                  {t("styles.previewSamplePrimary")}
                </label>
                <textarea
                  id={primTextId}
                  className="field__input style-preview__textarea"
                  rows={2}
                  value={rawPrimary}
                  placeholder={t("styles.previewSamplePlaceholder")}
                  aria-invalid={samplePrimInvalid || undefined}
                  onCompositionStart={() => {
                    composingPrimRef.current = true;
                  }}
                  onCompositionEnd={(e) => {
                    composingPrimRef.current = false;
                    setCommittedPrimary(e.currentTarget.value);
                  }}
                  onChange={(e) => {
                    const val = e.target.value;
                    setRawPrimary(val);
                    if (!composingPrimRef.current) setCommittedPrimary(val);
                  }}
                />
                {samplePrimInvalid ? (
                  <p className="field__error" role="alert">
                    {t("styles.fieldError.sampleText")}
                  </p>
                ) : (
                  <p className="field__hint">{t("styles.previewSampleHint")}</p>
                )}
              </div>
            )}
          </div>
        </details>
      )}
    </section>
  );
}
