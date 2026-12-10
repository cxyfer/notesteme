// 內建樣式的縮圖並排比較（pages.md §9、Issue #51）：
// 預設於合成範例畫布上比較全部內建樣式（無媒體時同樣可用）；有媒體時亦可透過 ItemPicker 改用真實影格。
// 維持成本控制：
//   - 縮圖進入視窗才排進佇列（IntersectionObserver；環境缺少時視為都在視窗內）。
//   - 一次只送一個請求，前一張完成（成功或失敗）才送下一張；換影音或背景時取消進行中請求並重來。
//   - 首張遇到 403 / 401 時中止同批其餘排程並顯示單一區塊錯誤。
import { useQuery } from "@tanstack/react-query";
import { useCallback, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import {
  PREVIEW_BACKGROUNDS,
  previewAssStyle,
  previewErrorReason,
  type PreviewBackground,
} from "../../api/assPreview";
import { api } from "../../api/client";
import { isApiError } from "../../api/errors";
import { queryKeys } from "../../api/queryKeys";
import {
  ErrorCallout,
  ItemPicker,
  SelectField,
  Spinner,
  type PreviewOptionsState,
} from "../../components";

type Thumb = { kind: "ok"; url: string } | { kind: "error"; error: unknown };

/** 和 ItemPicker 的第一頁共用快取：用來判斷是否顯示影音選擇器 */
const PICKER_LIMIT = 50;

export function BuiltinCompare({
  styles,
  onPreview,
}: {
  styles: readonly string[];
  onPreview?: ((name: string, initialState?: Partial<PreviewOptionsState>) => void) | undefined;
}) {
  const { t } = useTranslation();
  const [item, setItem] = useState("");
  const [background, setBackground] = useState<PreviewBackground>("dark");
  const items = useQuery({
    queryKey: queryKeys.items.picker(""),
    queryFn: ({ signal }) => api.get("/api/items", { query: { limit: PICKER_LIMIT }, signal }),
    staleTime: 60_000,
    retry: false,
  });
  const hasItems = items.isSuccess && (items.data.items ?? []).length > 0;

  return (
    <section className="tune-section" aria-labelledby="styles-compare">
      <h2 id="styles-compare" className="tune-section__title">
        {t("styles.compareTitle")}
      </h2>
      <p className="secondary">{t("styles.compareLead")}</p>
      <div className="style-compare__controls">
        <SelectField
          label={t("styles.previewBackground")}
          value={background}
          onChange={(e) => setBackground(e.target.value as PreviewBackground)}
          options={PREVIEW_BACKGROUNDS.map((bg) => ({
            value: bg,
            label: t(`styles.previewBg.${bg}`),
          }))}
        />
        {hasItems && (
          <ItemPicker
            value={item}
            onChange={setItem}
            emptyLabel={t("styles.compareSourceSample")}
          />
        )}
      </div>
      <CompareGrid
        key={`${item}:${background}`}
        item={item}
        background={background}
        styles={styles}
        onPreview={onPreview}
      />
    </section>
  );
}

/** 一組來源與背景的縮圖格：切換 item 或 background 時整個重新掛載（key），取消進行中請求並釋放所有 object URL。 */
function CompareGrid({
  item,
  background,
  styles,
  onPreview,
}: {
  item: string;
  background: PreviewBackground;
  styles: readonly string[];
  onPreview?: ((name: string, initialState?: Partial<PreviewOptionsState>) => void) | undefined;
}) {
  const { t } = useTranslation();
  const [visible, setVisible] = useState<ReadonlySet<string>>(() =>
    typeof IntersectionObserver === "undefined" ? new Set(styles) : new Set(),
  );
  const [results, setResults] = useState<Readonly<Record<string, Thumb>>>({});
  const [authError, setAuthError] = useState<unknown>(null);

  // 進行中的請求（一次只有一個）與世代防競態；卸載時取消並釋放所有 object URL
  const busy = useRef<AbortController | null>(null);
  const genRef = useRef(0);
  const urls = useRef<string[]>([]);
  useEffect(() => {
    const gen = ++genRef.current;
    return () => {
      if (genRef.current === gen) genRef.current += 1;
      // 清掉 busy：StrictMode 的模擬卸載後會重新掛載，被取消的請求不會自己清
      busy.current?.abort();
      busy.current = null;
      for (const u of urls.current) URL.revokeObjectURL(u);
      urls.current = [];
    };
  }, []);

  // 序列化：沒有進行中的請求時，送出第一個在視窗內、還沒有結果的樣式；401/403 時立即停止同批排程
  useEffect(() => {
    if (authError || busy.current) return;
    const next = styles.find((s) => visible.has(s) && !results[s]);
    if (!next) return;
    const gen = genRef.current;
    const ctrl = new AbortController();
    busy.current = ctrl;
    const done = (r: Thumb) => {
      if (busy.current === ctrl) busy.current = null;
      setResults((prev) => ({ ...prev, [next]: r }));
    };
    previewAssStyle(
      {
        style: next,
        ...(item ? { item } : {}),
        background,
      },
      ctrl.signal,
    )
      .then((res) => {
        if (ctrl.signal.aborted || gen !== genRef.current) return;
        const url = URL.createObjectURL(res.blob);
        urls.current.push(url);
        done({ kind: "ok", url });
      })
      .catch((error: unknown) => {
        if (ctrl.signal.aborted || gen !== genRef.current) return;
        if (isApiError(error) && (error.status === 401 || error.status === 403)) {
          if (busy.current === ctrl) busy.current = null;
          setAuthError(error);
          return;
        }
        done({ kind: "error", error });
      });
  }, [visible, results, styles, item, background, authError]);

  const onVisible = useCallback(
    (name: string) => setVisible((v) => (v.has(name) ? v : new Set([...v, name]))),
    [],
  );

  if (authError) {
    return (
      <ErrorCallout
        error={authError}
        message={t("styles.previewUnavailable", { reason: previewErrorReason(t, authError) })}
      />
    );
  }

  return (
    <ul className="style-compare">
      {styles.map((s) => (
        <ThumbCell
          key={s}
          name={s}
          item={item}
          background={background}
          result={results[s]}
          // 在視窗內、還沒有結果：正在渲染或排在前一張後面
          waiting={visible.has(s) && !results[s]}
          onVisible={onVisible}
          onPreview={onPreview}
        />
      ))}
    </ul>
  );
}

function ThumbCell({
  name,
  item,
  background,
  result,
  waiting,
  onVisible,
  onPreview,
}: {
  name: string;
  item: string;
  background: PreviewBackground;
  result: Thumb | undefined;
  waiting: boolean;
  onVisible: (name: string) => void;
  onPreview?: ((name: string, initialState?: Partial<PreviewOptionsState>) => void) | undefined;
}) {
  const { t } = useTranslation();
  const ref = useRef<HTMLLIElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el || typeof IntersectionObserver === "undefined") return;
    const io = new IntersectionObserver((entries) => {
      if (entries.some((e) => e.isIntersecting)) {
        onVisible(name);
        io.disconnect();
      }
    });
    io.observe(el);
    return () => io.disconnect();
  }, [name, onVisible]);
  return (
    <li ref={ref} className="style-compare__cell">
      <figure className="style-compare__figure">
        <button
          type="button"
          className="style-compare__trigger"
          onClick={() =>
            onPreview?.(name, {
              sourceMode: item ? "media" : "sample",
              item,
              background,
            })
          }
        >
          {/* WCAG 2.5.3：名稱由內容組成，保留可見文字於 accessible name 中，避免 aria-label 覆寫造成 mismatch */}
          <span className="visually-hidden">{t("styles.compareOpenPreview", { name })}</span>
          <span className="style-compare__frame" aria-busy={waiting}>
            {result?.kind === "ok" ? (
              <img
                className="style-compare__img"
                src={result.url}
                alt={t("styles.compareAlt", { name })}
              />
            ) : result?.kind === "error" ? (
              <span className="style-compare__note">
                {t("styles.previewUnavailable", { reason: previewErrorReason(t, result.error) })}
              </span>
            ) : waiting ? (
              <Spinner label={t("styles.previewLoading")} />
            ) : (
              <span className="style-compare__note secondary">{t("styles.compareQueued")}</span>
            )}
          </span>
        </button>
        <figcaption>{name}</figcaption>
      </figure>
    </li>
  );
}
