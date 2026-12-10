// 字幕句列表（design-language.md §6.2、LIB-R5～R7、R12）：虛擬化，長片數千句也只渲染可視範圍。
//
//   - 點時間碼跳到播放器的時間；目前播放的句子左側有 Cue 色條（另有文字，不只靠顏色）。
//   - 顯示模式：原始、正規化、校正、差異（逐字）、譯文、對照、已編輯。切換模式時記住可視範圍第一句的時間，
//     新的字幕到了再捲回同一個時間，捲動位置不變（LIB-R5）。
//   - 字幕是不可信輸入：只當純文字渲染；元素設定字幕自己的 lang（NFR-I18N-3）。
//   - 播放時自動捲動，讓目前句保持在視窗中間；使用者手動捲動後停止，顯示「回到目前位置」。
import {
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
} from "react";
import { useTranslation } from "react-i18next";

import {
  Button,
  ErrorCallout,
  Spinner,
  VirtualList,
  type RowFocusProps,
  type VirtualListHandle,
} from "../../components";
import { formatNumber, formatTimecode } from "../../i18n";
import { alignCues, cueAt, joinText, type Cue } from "./cues";
import { modeVariant, useCues, useDiffBase, type CueSet } from "./data";
import { diffChars, hasChanges, type DiffPart } from "./diff";
import type { CueMode } from "./search";

const CENTER = "center";
const START = "start";
/** 時間不是來源提供的句子，時間碼旁的空心小圓點（design-language.md §6.2） */
const TIMING_MARK = "◦";

export type CueRow =
  | {
      kind: "single";
      key: string;
      start: number;
      end: number;
      cue: Cue;
      lang: string;
      /** 「校正」模式還沒有校正結果時，顯示校正前的句子並標「尚未校正」 */
      pending?: boolean;
    }
  | {
      kind: "diff";
      key: string;
      start: number;
      end: number;
      parts: DiffPart[];
      /** 這一段還沒有校正或校對結果（處理中） */
      pending: boolean;
      pendingStage?: "correct" | "proofread";
      changed: boolean;
      lang: string;
      timing?: string | undefined;
      reflection?: string | undefined;
    }
  | {
      kind: "parallel";
      key: string;
      start: number;
      end: number;
      original: string;
      translated: string;
      lang: string;
      targetLang: string;
      reflection?: string;
    };

function collectReflections(cues: readonly Cue[]): string | undefined {
  const list = cues.map((c) => c.reflection?.trim()).filter((r): r is string => !!r);
  return list.length > 0 ? list.join("\n") : undefined;
}

export function singleRows(set: CueSet, pending = false): CueRow[] {
  return set.cues.map((cue) => ({
    kind: "single",
    key: `${cue.index}-${cue.start}`,
    start: cue.start,
    end: cue.end,
    cue,
    lang: set.lang,
    ...(pending ? { pending } : {}),
  }));
}

/**
 * 差異的列。done 為 false（處理中）時，沒有目標結果的段落標示為尚未處理；
 * 完成時沒有對應段落代表整句刪除。
 */
export function diffRows(
  base: CueSet,
  target: CueSet | null,
  done: boolean,
  pendingStage: "correct" | "proofread" = "correct",
): CueRow[] {
  const groups = alignCues(base.cues, target?.cues ?? []);
  return groups.map((g, i) => {
    const before = joinText(g.a, base.lang);
    const after = joinText(g.b, target?.lang ?? base.lang);
    const pending = g.b.length === 0 && !done;
    const parts = pending ? [{ type: "eq" as const, text: before }] : diffChars(before, after);
    const reflection = collectReflections(g.b);
    return {
      kind: "diff",
      key: `g${i}-${g.start}`,
      start: g.start,
      end: g.end,
      parts,
      pending,
      pendingStage,
      changed: !pending && hasChanges(parts),
      lang: target?.lang ?? base.lang,
      timing: (g.b[0] ?? g.a[0])?.timing,
      ...(reflection ? { reflection } : {}),
    };
  });
}

export function parallelRows(original: CueSet, translated: CueSet): CueRow[] {
  return alignCues(original.cues, translated.cues).map((g, i) => {
    const reflection = collectReflections(g.b);
    return {
      kind: "parallel",
      key: `p${i}-${g.start}`,
      start: g.start,
      end: g.end,
      original: joinText(g.a, original.lang),
      translated: joinText(g.b, translated.lang),
      lang: original.lang,
      targetLang: translated.lang,
      ...(reflection ? { reflection } : {}),
    };
  });
}

function rowText(r: CueRow): string {
  switch (r.kind) {
    case "single":
      return r.cue.text;
    case "diff":
      return r.parts.map((p) => p.text).join("");
    case "parallel":
      return `${r.original}\n${r.translated}`;
  }
}

function rowReflection(r: CueRow): string | undefined {
  switch (r.kind) {
    case "single":
      return r.cue.reflection?.trim() || undefined;
    case "diff":
    case "parallel":
      return r.reflection;
  }
}

export interface CueListProps {
  itemId: string;
  mode: CueMode;
  modes: readonly CueMode[];
  onModeChange: (mode: CueMode) => void;
  /** 對照模式的原文用哪個變體（校正 > 正規化 > 原始） */
  originalVariant: string;
  /** 翻譯的目標語言（多個時可以選） */
  targetLangs: readonly string[];
  /** 校正是否已完成（差異模式判斷「尚未校正」與「整句刪除」） */
  correctDone: boolean;
  /** 雙語校對是否已完成（校對差異模式判斷「尚未校對」與「整句刪除」） */
  proofreadDone?: boolean;
  currentTime: number;
  onSeek: (seconds: number) => void;
}

export function CueList({
  itemId,
  mode,
  modes,
  onModeChange,
  originalVariant,
  targetLangs,
  correctDone,
  proofreadDone = false,
  currentTime,
  onSeek,
}: CueListProps) {
  const { t } = useTranslation();
  const [lang, setLang] = useState<string | undefined>(undefined);
  const translatedLang = lang && targetLangs.includes(lang) ? lang : undefined;
  const isProofreadDiff = mode === "proofread-diff";
  const needsTarget =
    mode === "translated" || mode === "proofread" || isProofreadDiff || mode === "parallel";

  const primaryVariant =
    mode === "parallel" && modes.includes("proofread") ? "proofread" : modeVariant(mode);
  const primary = useCues(itemId, primaryVariant, needsTarget ? translatedLang : undefined);
  // 對照模式優先嘗試 proofread；若該目標語言沒有 proofread 產出（例如 OpenCC 轉換語言預設不校對），退回 translated。
  const parallelFallback =
    mode === "parallel" &&
    primaryVariant === "proofread" &&
    primary.isSuccess &&
    !primary.isPlaceholderData &&
    primary.data === null;
  const fallbackTranslated = useCues(
    itemId,
    parallelFallback ? "translated" : undefined,
    parallelFallback ? translatedLang : undefined,
  );
  // 校對差異模式：若沒指定語言，等 proofread 結果決定目標語言後再讀同語言的 translated 初譯。
  const proofreadLang = !primary.isPlaceholderData && primary.data ? primary.data.lang : undefined;
  const draftLang = translatedLang ?? proofreadLang;
  const draftEnabled =
    isProofreadDiff &&
    (translatedLang !== undefined || (!primary.isPending && !primary.isPlaceholderData));
  const draft = useCues(
    itemId,
    draftEnabled ? "translated" : undefined,
    draftEnabled ? draftLang : undefined,
  );
  // 校正前的句子：差異模式一定要；「校正」模式在還沒有校正結果（404）時拿來顯示「尚未校正」
  const correctedMissing = mode === "corrected" && primary.isSuccess && primary.data === null;
  const useBase = mode === "diff" || correctedMissing;
  const base = useDiffBase(itemId, useBase);
  const useOriginal = mode === "parallel";
  const original = useCues(itemId, useOriginal ? originalVariant : undefined);

  const rows = useMemo<CueRow[] | undefined>(() => {
    if (primary.isPending) return undefined;
    if (mode === "diff") {
      if (base.isPending) return undefined;
      if (!base.data) return primary.data ? singleRows(primary.data) : [];
      return diffRows(base.data, primary.data ?? null, correctDone, "correct");
    }
    if (isProofreadDiff) {
      if (primary.error || (draftEnabled && draft.error)) return undefined;
      if (!primary.isPlaceholderData && proofreadDone && !primary.data) return [];
      if (draft.isPending) return undefined;
      if (!draft.data) return primary.data ? singleRows(primary.data) : [];
      return diffRows(draft.data, primary.data ?? null, proofreadDone, "proofread");
    }
    if (correctedMissing) {
      if (base.isPending) return undefined;
      return base.data ? singleRows(base.data, true) : [];
    }
    if (mode === "parallel") {
      if (original.isPending || (parallelFallback && fallbackTranslated.isPending)) {
        return undefined;
      }
      const target = parallelFallback ? fallbackTranslated.data : primary.data;
      if (!target || !original.data) return target ? singleRows(target) : [];
      return parallelRows(original.data, target);
    }
    return primary.data ? singleRows(primary.data) : [];
  }, [
    mode,
    isProofreadDiff,
    correctDone,
    proofreadDone,
    correctedMissing,
    parallelFallback,
    primary.data,
    primary.error,
    primary.isPending,
    primary.isPlaceholderData,
    fallbackTranslated.data,
    fallbackTranslated.isPending,
    draftEnabled,
    draft.data,
    draft.error,
    draft.isPending,
    base.data,
    base.isPending,
    original.data,
    original.isPending,
  ]);

  // 只看這個模式實際用到的 query：停用的 query 也可能帶著 placeholder（keepPreviousData）
  const loading =
    primary.isPlaceholderData ||
    (parallelFallback && fallbackTranslated.isPlaceholderData) ||
    (isProofreadDiff && draft.isPlaceholderData) ||
    (useBase && base.isPlaceholderData) ||
    (useOriginal && original.isPlaceholderData);
  const error =
    primary.error ??
    (parallelFallback ? fallbackTranslated.error : null) ??
    (isProofreadDiff ? draft.error : null) ??
    (useBase ? base.error : null) ??
    (useOriginal ? original.error : null);

  // ---- 搜尋 ----
  const [query, setQuery] = useState("");
  const q = query.trim().toLocaleLowerCase();
  const shown = useMemo(
    () => (rows && q ? rows.filter((r) => rowText(r).toLocaleLowerCase().includes(q)) : rows),
    [rows, q],
  );
  const shownLang = primary.data?.lang ?? (isProofreadDiff ? draft.data?.lang : undefined);
  const showReflection =
    mode === "translated" || mode === "proofread" || mode === "parallel" || isProofreadDiff;
  const [expandedReflections, setExpandedReflections] = useState<ReadonlySet<string>>(
    () => new Set(),
  );
  const toggleReflection = useCallback((reflKey: string) => {
    setExpandedReflections((prev) => {
      const next = new Set(prev);
      if (next.has(reflKey)) next.delete(reflKey);
      else next.add(reflKey);
      return next;
    });
  }, []);

  // ---- 目前句與自動捲動 ----
  const listRef = useRef<VirtualListHandle>(null);
  const active = shown ? cueAt(shown, currentTime) : -1;
  const activeRow = shown && active >= 0 && currentTime < shown[active]!.end + 1 ? active : -1;
  const [follow, setFollow] = useState(true);
  // 程式捲動（跟隨播放、切換模式）的時間：之後短時間內的 scroll 事件不算使用者捲動
  const programmatic = useRef(0);
  const scrollTo = useCallback((i: number, align: "start" | "center") => {
    programmatic.current = performance.now();
    listRef.current?.scrollToIndex(i, align);
  }, []);
  useEffect(() => {
    if (follow && activeRow >= 0) scrollTo(activeRow, CENTER);
  }, [follow, activeRow, scrollTo]);
  const stopFollow = useCallback(() => setFollow(false), []);
  const onUserScroll = useCallback(() => {
    // 拖曳捲軸沒有 wheel／touch 事件：程式捲動之外的 scroll 都當成使用者捲動
    if (performance.now() - programmatic.current > 500) setFollow(false);
  }, []);
  const backToCurrent = () => {
    setFollow(true);
    scrollTo(activeRow, CENTER);
  };

  // ---- 切換模式時保留捲動位置：記住第一句的時間，新的字幕到了再捲回去 ----
  const anchor = useRef<number | null>(null);
  const changeMode = (m: CueMode) => {
    if (m === mode) return;
    const first = listRef.current?.firstVisibleIndex() ?? -1;
    anchor.current = shown && first >= 0 ? shown[first]!.start : null;
    onModeChange(m);
  };
  useEffect(() => {
    if (anchor.current === null || !shown || loading) return;
    const i = Math.max(0, cueAt(shown, anchor.current));
    anchor.current = null;
    scrollTo(i, START);
  }, [shown, loading, scrollTo]);

  return (
    <section className="cues" aria-labelledby="cues-title">
      <h2 id="cues-title" className="visually-hidden">
        {t("item.cues.title")}
      </h2>
      <div className="cues__bar">
        <div className="segmented" role="radiogroup" aria-label={t("item.cues.mode")}>
          {modes.map((m) => (
            <button
              key={m}
              type="button"
              role="radio"
              aria-checked={m === mode}
              className="segmented__option"
              onClick={() => changeMode(m)}
            >
              {t(`item.cues.modes.${m}`)}
            </button>
          ))}
        </div>
        {needsTarget && targetLangs.length > 1 && (
          <label className="cues__lang">
            <span>{t("item.cues.targetLang")}</span>
            <select
              value={translatedLang ?? ""}
              onChange={(e: ChangeEvent<HTMLSelectElement>) => setLang(e.target.value || undefined)}
            >
              <option value="">{t("item.cues.latestLang")}</option>
              {targetLangs.map((l) => (
                <option key={l} value={l}>
                  {l}
                </option>
              ))}
            </select>
          </label>
        )}
        <label className="cues__search">
          <span className="visually-hidden">{t("item.cues.search")}</span>
          <input
            type="search"
            className="field__input"
            placeholder={t("item.cues.searchPlaceholder")}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === "Escape") setQuery("");
            }}
          />
        </label>
      </div>
      <p className="cues__meta secondary num" aria-live="polite">
        {shown &&
          (q
            ? t("item.cues.matches", { count: shown.length, formatted: formatNumber(shown.length) })
            : t("item.cues.count", { count: shown.length, formatted: formatNumber(shown.length) }))}
        {shownLang && (
          <span className="cues__langs">
            {needsTarget
              ? t("item.cues.langTarget", { lang: shownLang })
              : t("item.cues.langSource", { lang: shownLang })}
          </span>
        )}
        {loading && <Spinner label={t("item.cues.loading")} />}
      </p>
      {(mode === "diff" || isProofreadDiff) && <DiffLegend />}

      {error && !rows ? (
        <ErrorCallout
          error={error}
          actions={[
            {
              label: t("common.retry"),
              onClick: () => {
                void primary.refetch();
                if (mode === "diff" || correctedMissing) void base.refetch();
                if (isProofreadDiff) void draft.refetch();
                if (mode === "parallel") {
                  void original.refetch();
                  if (parallelFallback) void fallbackTranslated.refetch();
                }
              },
            },
          ]}
        />
      ) : !shown ? (
        <Spinner label={t("item.cues.loading")} showLabel />
      ) : shown.length === 0 ? (
        <p className="cues__empty secondary">
          {q ? t("item.cues.noMatches") : t("item.cues.empty")}
        </p>
      ) : (
        <div
          className="cues__wrap"
          onWheel={stopFollow}
          onTouchMove={stopFollow}
          onScrollCapture={onUserScroll}
          onKeyDown={(e) => {
            if (["ArrowDown", "ArrowUp", "PageDown", "PageUp", "Home", "End"].includes(e.key))
              stopFollow();
          }}
        >
          {!follow && activeRow >= 0 && (
            <Button className="cues__follow" onClick={backToCurrent}>
              {t("item.cues.backToCurrent")}
            </Button>
          )}
          <VirtualList
            ref={listRef}
            className="cues__list"
            label={t("item.cues.listLabel")}
            items={shown}
            getKey={(r) => r.key}
            estimateSize={mode === "parallel" ? 64 : 40}
            overscan={12}
            renderItem={(r, { index, focusProps }) => {
              const reflKey = `${mode}:${shownLang ?? ""}:${r.key}`;
              return (
                <CueLine
                  row={r}
                  current={index === activeRow}
                  focusProps={focusProps}
                  onSeek={onSeek}
                  showReflection={showReflection}
                  reflectionExpanded={expandedReflections.has(reflKey)}
                  onToggleReflection={() => toggleReflection(reflKey)}
                />
              );
            }}
          />
        </div>
      )}
    </section>
  );
}

function DiffLegend() {
  const { t } = useTranslation();
  return (
    <p className="cues__legend secondary">
      <del className="diff__del">{t("item.cues.diffDeleted")}</del>
      <ins className="diff__ins">{t("item.cues.diffInserted")}</ins>
    </p>
  );
}

function TimingMark({ timing }: { timing?: string | undefined }) {
  const { t } = useTranslation();
  // 沒有記號時仍輸出空的佔位：.cue 是三欄 grid，少一個子元素文字會掉進 12px 的第二欄
  if (!timing || timing === "source") return <span className="cue__timing" aria-hidden="true" />;
  const label = t(`timing.${timing}`, { defaultValue: timing });
  return (
    <span className="cue__timing" title={label}>
      <span aria-hidden="true">{TIMING_MARK}</span>
      <span className="visually-hidden">{label}</span>
    </span>
  );
}

function CueLine({
  row,
  current,
  focusProps,
  onSeek,
  showReflection,
  reflectionExpanded,
  onToggleReflection,
}: {
  row: CueRow;
  current: boolean;
  focusProps: RowFocusProps;
  onSeek: (s: number) => void;
  showReflection: boolean;
  reflectionExpanded: boolean;
  onToggleReflection: () => void;
}) {
  const { t } = useTranslation();
  const reflId = useId();
  const time = formatTimecode(row.start);
  const reflection = showReflection ? rowReflection(row) : undefined;
  let body: ReactNode;
  switch (row.kind) {
    case "single":
      body = (
        <p className="cue__text" lang={row.lang || undefined}>
          {row.cue.text}
          {row.pending && <small className="cue__tag">{t("item.cues.notCorrected")}</small>}
        </p>
      );
      break;
    case "diff":
      body = (
        <p className="cue__text" lang={row.lang || undefined}>
          {row.parts.map((p, i) =>
            p.type === "eq" ? (
              <span key={i}>{p.text}</span>
            ) : p.type === "del" ? (
              <del key={i} className="diff__del">
                <span className="visually-hidden">{t("item.cues.srDeleted")}</span>
                {p.text}
              </del>
            ) : (
              <ins key={i} className="diff__ins">
                <span className="visually-hidden">{t("item.cues.srInserted")}</span>
                {p.text}
              </ins>
            ),
          )}
          {row.pending && (
            <small className="cue__tag">
              {t(
                row.pendingStage === "proofread"
                  ? "item.cues.notProofread"
                  : "item.cues.notCorrected",
              )}
            </small>
          )}
        </p>
      );
      break;
    case "parallel":
      body = (
        <div className="cue__text">
          <p lang={row.lang || undefined}>{row.original}</p>
          <p className="cue__translated" lang={row.targetLang || undefined}>
            {row.translated}
          </p>
        </div>
      );
      break;
  }
  return (
    <div
      className="cue"
      data-current={current || undefined}
      data-changed={row.kind === "diff" && row.changed ? true : undefined}
    >
      <button
        type="button"
        className="cue__time num"
        aria-current={current ? "true" : undefined}
        aria-label={t(current ? "item.cues.seekCurrent" : "item.cues.seekTo", { time })}
        onClick={() => onSeek(row.start)}
        {...focusProps}
      >
        {time}
      </button>
      <TimingMark
        timing={
          row.kind === "single" ? row.cue.timing : row.kind === "diff" ? row.timing : undefined
        }
      />
      <div className="cue__content">
        {body}
        {reflection && (
          <div className="cue__reflection-wrap">
            <button
              type="button"
              className="cue__reflection-toggle"
              aria-expanded={reflectionExpanded}
              aria-controls={reflectionExpanded ? reflId : undefined}
              onClick={onToggleReflection}
            >
              {t(reflectionExpanded ? "item.cues.hideReflection" : "item.cues.showReflection")}
            </button>
            {reflectionExpanded && (
              <p id={reflId} className="cue__reflection">
                {reflection}
              </p>
            )}
          </div>
        )}
      </div>
    </div>
  );
}
