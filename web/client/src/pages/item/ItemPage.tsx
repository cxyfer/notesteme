// 影音詳情（docs/ui/pages.md §4；LIB-R5～R7、R11、R12；PIPE-R7、R13、R15；OBS-2）。
//
//   標題列（標題、頻道、平台、長度、語言）與主要動作（重新處理、下載、停止處理、刪除）
//   完整版時間帶（StatusBand variant="full"）：與播放器同步的播放頭，點擊、方向鍵移動；底軌的說話密度、章節、畫面刻度，
//   步驟帶的 chunk 進度（LIB-R29），拖曳選取後「重新校正這段」「複製這段字幕」（docs/ui/README.md 10.26、10.30）
//   播放器（YouTube／Bilibili 嵌入、本機／Podcast 的 HTML5 media）＋ 分頁：字幕、步驟、紀錄、輸出
//
// 路由參數可能是影音代號（yt:…）：detail 讀到之後，其他 API 與 query key 一律用 detail.id，SSE 的失效表才對得上。
// 這個頁面用 lazy route 載入（router.tsx），不算進初始 bundle。
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRouteApi, Link, useNavigate } from "@tanstack/react-router";
import {
  lazy,
  Suspense,
  useCallback,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
  type KeyboardEvent,
} from "react";
import { useTranslation } from "react-i18next";

import { StatusBand, type BandMark, type StatusBandStage } from "@shared";

import { api, apiPath } from "../../api/client";
import { describeError } from "../../api/describeError";
import { isApiError } from "../../api/errors";
import { queryKeys } from "../../api/queryKeys";
import type { components } from "../../api/schema";
import { Button, EmptyState, ErrorCallout, MoreMenu, Spinner, useToast } from "../../components";
import { useServerEvent } from "../../events/useEventStream";
import { formatDate, formatDateTime, formatTimecode } from "../../i18n";
import { usePageTitle } from "../../shell/usePageTitle";
import { BAND_STAGES, badgeStatus, bandStatus, type ApiItemDetail } from "../../lib/stageView";
import type { ActionKind } from "../../lib/stageActions";
import { ChapterList, ChapterTrack, RangeBar, chapterIndexAt, toChapters } from "./Chapters";
import {
  bandSegments as chunkBandSegments,
  chunkLabel,
  chunkList,
  chunkSummary,
  correctChunksIn,
  stageChunks,
  useChunks,
} from "./chunks";
import { cueAt, parseCueTime } from "./cues";
import { DensityTrack, densitySummary, speechDensity } from "./density";
import { chapterTarget, ownsPlaybackKeys } from "./playKeys";
import { CueList } from "./CueList";
import {
  availableModes,
  defaultMode,
  latestConfig,
  modeVariant,
  targetLangs,
  useCues,
  useOutputs,
  useRuns,
} from "./data";
import { isEditableTarget, modalOpen } from "../../shell/keyboard";
import { DeleteDialog } from "./DeleteDialog";
import { ReadStateButton } from "./ReadStateButton";
import { FramesPanel, NotePanel, useFrames } from "./NotePanels";
import { OutputsPanel, downloadUrl } from "./OutputsPanel";
import { Player, type PlayerHandle } from "./Player";
import { RerunDialog } from "./RerunDialog";
import { sourceLabel } from "./sourceLabel";
import { RunsPanel } from "./RunsPanel";
import { VersionsSection } from "./Versions";
import {
  ITEM_TABS,
  validateItemSearch,
  type CueMode,
  type ItemSearch,
  type ItemTab,
} from "./search";
import { CancelDialog, CookieDialog } from "./SmallDialogs";
import { AttachMediaDialog } from "./AttachMediaDialog";
import { StagePanel, orderedStages } from "./StagePanel";
import { HubOrigin } from "../../lib/hub/HubOrigin";
import { HubShares } from "../../lib/hub/HubShares";
import { BetterSource } from "./BetterSource";
import { SummaryBlock } from "./SummaryBlock";

// M5-S9：「分享到 Hub」的對話框只在打開時載入
const HubShareDialog = lazy(() =>
  import("../hub/HubShareDialog").then((m) => ({ default: m.HubShareDialog })),
);
import "../../styles/ui5.css";

const route = getRouteApi("/app/items/$id");

const ACTIVE = new Set(["pending", "running", "waiting", "awaiting_agent"]);

function byStageStatus(stages: readonly { stage: string; status: string }[], stage: string) {
  return stages.find((s) => s.stage === stage)?.status;
}

/** 更好的字幕來源的預估是從這個步驟開始算的（SRC-R23） */
const BETTER_SOURCE_FROM = "transcript";

function safeHttpUrl(raw?: string | null): string | null {
  if (!raw) return null;
  try {
    const u = new URL(raw);
    return u.protocol === "https:" || u.protocol === "http:" ? u.toString() : null;
  } catch {
    return null;
  }
}

export function ItemPage() {
  const { t } = useTranslation();
  const { id: param } = route.useParams();
  const rawSearch = route.useSearch();
  const search = useMemo(
    () => validateItemSearch(rawSearch as Record<string, unknown>),
    [rawSearch],
  );
  const navigate = route.useNavigate();
  const qc = useQueryClient();
  const toast = useToast();

  const detail = useQuery({
    queryKey: queryKeys.items.detail(param),
    queryFn: ({ signal }) =>
      api.get<"/api/items/{id}">(apiPath("/api/items/{id}", { id: param }), { signal }),
    staleTime: 10_000,
  });
  const d = detail.data;
  usePageTitle(d?.title || t("pages.item.title"));

  // 用代號進來時，SSE 只讓 detail(<ID>) 失效：這裡另外讓路由參數的 key 失效
  useServerEvent(
    (ev) => {
      if (!d || param === d.id) return;
      if (ev.item_id === d.id || ev.item === d.ref)
        void qc.invalidateQueries({ queryKey: queryKeys.items.detail(param) });
    },
    ["stage.status", "item.deleted", "item.restored"],
  );

  const backToLibrary = () => void navigate({ to: "/library" });
  const restore = async (itemId: string) => {
    try {
      await api.post(apiPath("/api/trash/{id}/restore", { id: itemId }));
      void qc.invalidateQueries({ queryKey: queryKeys.items.lists() });
      void qc.invalidateQueries({ queryKey: queryKeys.trash });
      await detail.refetch();
    } catch (err) {
      toast.show({ title: describeError(t, err) });
    }
  };
  if (detail.isPending) {
    return (
      <>
        <h1 className="page__title">{t("pages.item.title")}</h1>
        <Spinner label={t("item.loading")} showLabel />
      </>
    );
  }
  if (!d) {
    const err = detail.error;
    const inTrash = isApiError(err) && err.code === "in_trash";
    const notFound = isApiError(err) && err.status === 404 && !inTrash;
    return (
      <>
        <h1 className="page__title">{t("pages.item.title")}</h1>
        {notFound ? (
          <EmptyState
            message={t("item.notFound")}
            action={{
              label: t("pages.notFound.back"),
              onClick: backToLibrary,
            }}
          />
        ) : (
          <ErrorCallout
            error={err}
            actions={
              inTrash
                ? [
                    {
                      label: t("item.restore"),
                      primary: true,
                      onClick: () => void restore(err.body.item_id || param),
                    },
                  ]
                : [{ label: t("common.retry"), onClick: () => void detail.refetch() }]
            }
          />
        )}
      </>
    );
  }
  return (
    <ItemView
      d={d}
      search={search}
      setSearch={(patch, replace) =>
        void navigate({
          search: (prev: ItemSearch) => validateItemSearch({ ...prev, ...patch }),
          ...(replace !== undefined ? { replace } : {}),
        })
      }
    />
  );
}

function ItemView({
  d,
  search,
  setSearch,
}: {
  d: ApiItemDetail;
  search: ItemSearch;
  setSearch: (patch: Partial<Record<keyof ItemSearch, unknown>>, replace?: boolean) => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const navigate = useNavigate();
  const id = d.id;
  const title = d.title || t("library.untitled");
  // 頻道名稱（詳情 API 的 channel_name）；頻道還沒有名稱時退回頻道 ID
  const channelName = d.channel_name || d.channel_id || "";
  const stages = useMemo(() => orderedStages(d.stages ?? []), [d.stages]);
  const runs = useRuns(id);
  const outputs = useOutputs(id);
  const edited = useCues(id, "edited");
  const hasEdited = !!edited.data?.cues.length;
  const modes = useMemo(() => availableModes(stages, hasEdited), [stages, hasEdited]);
  // 沒有指定模式時，第一次決定的預設就固定下來：之後步驟狀態改變（SSE）不會換掉使用者正在看的模式
  const computed = defaultMode(modes, stages);
  const [initialMode, setInitialMode] = useState<CueMode | undefined>(computed);
  if (initialMode === undefined && computed) setInitialMode(computed);
  const mode: CueMode | undefined =
    search.mode && modes.includes(search.mode)
      ? search.mode
      : initialMode && modes.includes(initialMode)
        ? initialMode
        : computed;
  const correctDone = byStageStatus(stages, "correct") === "done";
  const proofreadDone = byStageStatus(stages, "proofread") === "done";
  const tab: ItemTab = search.tab ?? "subtitles";
  const targets = targetLangs(runs.data?.runs ?? undefined);
  const originalVariant = modes.includes("corrected")
    ? "corrected"
    : modes.includes("normalized")
      ? "normalized"
      : "source";

  // ---- 播放器與播放頭 ----
  const player = useRef<PlayerHandle>(null);
  const [time, setTime] = useState(search.t ?? 0);
  const seek = useCallback((s: number) => {
    setTime(s);
    player.current?.seek(s);
  }, []);

  // 章節（CHAP-R7）：時間帶的章節線與 hover、播放器下的清單、[／] 與 Shift + ←／→
  const chapters = useMemo(() => toChapters(d.chapters), [d.chapters]);
  const chapterStarts = useMemo(() => chapters.map((c) => c.start), [chapters]);
  const chapterAt = useCallback(
    (s: number) => {
      const i = chapterIndexAt(chapters, s);
      return i >= 0 ? chapters[i]!.title : "";
    },
    [chapters],
  );
  // 時間帶拖曳選取的範圍（「重新校正這段」「複製這段字幕」）
  const [range, setRange] = useState<{ from: number; to: number } | null>(null);

  // hover 時間帶時顯示那個時間點的字幕句（和字幕分頁共用同一份快取）
  const hoverCues = useCues(id, mode ? modeVariant(mode) : undefined);
  const describeTime = useCallback(
    (s: number) => {
      const cs = hoverCues.data?.cues ?? [];
      const i = cueAt(cs, s);
      return i >= 0 && s < cs[i]!.end ? cs[i]!.text : "";
    },
    [hoverCues.data],
  );

  // 說話密度（density.tsx）：固定用原始字幕，不跟著顯示模式變
  const densityVariant = modes.includes("source")
    ? "source"
    : modes.includes("normalized")
      ? "normalized"
      : undefined;
  const densityCues = useCues(id, densityVariant);
  const densityValues = useMemo(
    () => speechDensity(densityCues.data?.cues ?? [], d.duration_s ?? 0),
    [densityCues.data, d.duration_s],
  );
  const density = useMemo(
    () => densitySummary(densityCues.data?.cues ?? [], d.duration_s ?? 0, densityValues),
    [densityCues.data, d.duration_s, densityValues],
  );
  // 畫面刻度：和畫面分頁共用同一份快取；frames 步驟完成才讀（沒有畫面的 404 no_frames 是 null）
  const frames = useFrames(id, byStageStatus(stages, "frames") === "done");
  const marks = useMemo<BandMark[]>(
    () =>
      (frames.data?.frames ?? [])
        .map((f) => ({
          at: parseCueTime(f.at),
          selected: f.selected,
          label: f.caption
            ? t("item.band.frameCaption", { n: f.n, caption: f.caption })
            : t("item.band.frame", { n: f.n }),
        }))
        .filter((m) => Number.isFinite(m.at)),
    [frames.data, t],
  );
  const selectedFrames = marks.filter((m) => m.selected).length;
  const bandDescId = useId();
  // 步驟帶（§6.1）：LLM 步驟還沒完成時，依這次執行各 chunk 的時間範圍畫出處理到哪裡（chunks.ts，LIB-R29）
  const byStage = new Map(stages.map((s) => [s.stage, s]));
  const stageName = (s: string) => t(`stage.${s}`, { defaultValue: s });
  const chunks = useChunks(id, stages);
  const chunkSummaries: string[] = [];
  const bands: StatusBandStage[] = BAND_STAGES.map((key) => {
    const run = byStage.get(key);
    const cs = run && run.status !== "done" ? stageChunks(chunks.data, key) : [];
    if (cs.length) chunkSummaries.push(chunkSummary(t, stageName(key), cs));
    return {
      key,
      status: bandStatus(run),
      label:
        chunkLabel(t, stageName(key), run?.status, cs) ??
        t("library.stageStatus", {
          stage: stageName(key),
          status: t(`status.${run ? badgeStatus(run) : "pending"}`),
        }),
      ...(cs.length ? { segments: chunkBandSegments(cs) } : {}),
    };
  });
  // 「重新校正這段」：correct 用 API 處理、而且有切分過（有時間範圍的 chunk）時才有（rerun 的 chunks 只在 api 有作用）
  const canRecorrect =
    byStage.get("correct")?.executor === "api" &&
    (chunks.data ?? []).some((c) => c.stage === "correct" && !!c.start);
  const [rerunChunks, setRerunChunks] = useState<string | undefined>();
  const [recorrecting, setRecorrecting] = useState(false);
  async function recorrect(r: { from: number; to: number }) {
    setRecorrecting(true);
    try {
      const nums = await correctChunksIn(id, r.from, r.to);
      if (!nums.length) {
        toast.show({ title: t("item.range.recorrectNone") });
        return;
      }
      setRerunChunks(chunkList(nums));
      setRerunFrom("correct");
    } catch (err) {
      toast.show({ title: describeError(t, err) });
    } finally {
      setRecorrecting(false);
    }
  }

  const bandDesc = [
    density &&
      t("item.band.density", {
        from: formatTimecode(density.dense.from),
        to: formatTimecode(density.dense.to),
      }),
    density?.silence &&
      t("item.band.silence", {
        from: formatTimecode(density.silence.from),
        to: formatTimecode(density.silence.to),
      }),
    marks.length > 0 &&
      t("item.band.frames", {
        selected: selectedFrames,
        candidates: marks.length - selectedFrames,
      }),
    ...chunkSummaries,
  ]
    .filter(Boolean)
    .join(" ");

  // ---- 宣告（aria-live）：這部影音的步驟完成、失敗、需要處理 ----
  const [announcement, setAnnouncement] = useState("");
  useServerEvent(
    (ev) => {
      if (ev.item_id !== id && ev.item !== d.ref) return;
      const stage = stageName(ev.stage ?? "");
      if (ev.status === "failed") setAnnouncement(t("item.live.failed", { stage }));
      else if (ev.status === "blocked") setAnnouncement(t("item.live.blocked", { stage }));
      else if (ev.status === "done") setAnnouncement(t("item.live.done", { stage }));
    },
    ["stage.status"],
  );

  // ---- 動作 ----
  const [rerunFrom, setRerunFrom] = useState<string | null>(null);
  const [cookieOpen, setCookieOpen] = useState(false);
  const [deleteOpen, setDeleteOpen] = useState(false);
  const [hubOpen, setHubOpen] = useState(false);
  const [cancelOpen, setCancelOpen] = useState(false);
  const [attachMediaOpen, setAttachMediaOpen] = useState(false);
  const switchExecutor = useMutation({
    mutationFn: (stage: string) =>
      api.post<"/api/items/{id}/switch-executor">(
        apiPath("/api/items/{id}/switch-executor", { id }),
        { body: { stage, executor: "api" } },
      ),
    onSuccess: (_r, stage) => {
      void qc.invalidateQueries({ queryKey: queryKeys.items.detail(id) });
      toast.show({ title: t("item.actions.switched", { stage: stageName(stage) }) });
    },
    onError: (err) => toast.show({ title: describeError(t, err) }),
  });
  const updateYtDlp = useMutation({
    mutationFn: () => api.post("/api/tools/yt-dlp/update", { body: {} }),
    onSuccess: (r) =>
      toast.show({
        title: r?.rolled_back
          ? t("item.actions.ytdlpRolledBack", { version: r.version })
          : t("item.actions.ytdlpUpdated", { version: r?.version ?? "" }),
      }),
    onError: (err) => toast.show({ title: describeError(t, err) }),
  });
  // SRC-R6：略過等待自動字幕，立刻改用語音轉錄（不消耗重試次數）
  const useAsrNow = useMutation({
    mutationFn: () =>
      api.post<"/api/items/{id}/use-asr-now">(apiPath("/api/items/{id}/use-asr-now", { id })),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: queryKeys.items.detail(id) });
      toast.show({ title: t("item.actions.asrNow") });
    },
    onError: (err) => {
      void qc.invalidateQueries({ queryKey: queryKeys.items.detail(id) });
      toast.show({ title: describeError(t, err) });
    },
  });
  // DIG-R7：摘要後暫停的影音繼續處理
  const continueItem = useMutation({
    // 回 202：ResponseOf 只認 200／201，型別自己標
    mutationFn: () =>
      api.post(apiPath("/api/items/{id}/continue", { id })) as Promise<
        components["schemas"]["ContinueOutputBody"] | undefined
      >,
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: queryKeys.items.detail(id) });
      toast.show({ title: t("item.summary.continued", { stage: stageName(r?.continued ?? "") }) });
    },
    onError: (err) => {
      void qc.invalidateQueries({ queryKey: queryKeys.items.detail(id) });
      toast.show({ title: describeError(t, err) });
    },
  });
  const awaitingStage = stages.find(
    (s) => s.status === "blocked" && s.block_reason === "awaiting_user",
  )?.stage;
  const onAction = (stage: string, a: ActionKind) => {
    switch (a.kind) {
      case "rerun":
        setRerunFrom(a.from ?? stage);
        break;
      case "continue":
        continueItem.mutate();
        break;
      case "cancel":
        setCancelOpen(true);
        break;
      case "switchToApi":
        switchExecutor.mutate(stage);
        break;
      case "uploadCookie":
        setCookieOpen(true);
        break;
      case "updateYtDlp":
        updateYtDlp.mutate();
        break;
      case "useAsrNow":
        useAsrNow.mutate();
        break;
      case "settings":
        void navigate({ to: "/settings/$section", params: { section: a.section } });
        break;
      case "unknown":
        void navigate({ to: "/settings/$section", params: { section: "services" } });
        break;
    }
  };

  const showRuns = () => setSearch({ tab: "runs" }, true);
  // README §3.6：1–4 切換字幕、畫面、筆記、紀錄分頁（UI-7）；Space、←／→、[／] 控制播放（UI-8）
  const keyState = useRef({ setSearch, time, chapterStarts, seek });
  useEffect(() => {
    keyState.current = { setSearch, time, chapterStarts, seek };
  });
  useEffect(() => {
    const map: Record<string, ItemTab> = {
      "1": "subtitles",
      "2": "frames",
      "3": "note",
      "4": "runs",
    };
    function onKey(e: globalThis.KeyboardEvent) {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (isEditableTarget(e.target) || modalOpen()) return;
      const k = keyState.current;
      const tab = map[e.key];
      if (tab) {
        if (e.repeat) return;
        e.preventDefault();
        k.setSearch({ tab }, true);
        return;
      }
      if (e.key === "[" || e.key === "]") {
        const to = chapterTarget(k.chapterStarts, k.time, e.key === "[" ? -1 : 1);
        if (to === undefined) return;
        e.preventDefault();
        k.seek(to);
        return;
      }
      // Space 與方向鍵：焦點在有自己用途的元素上時不接手；播放器不能控制時不擋預設行為（例如捲動）
      if (ownsPlaybackKeys(e.target) || e.shiftKey) return;
      const handled =
        e.key === " "
          ? !e.repeat && !!player.current?.toggle()
          : e.key === "ArrowLeft" || e.key === "ArrowRight"
            ? !!player.current?.nudge(e.key === "ArrowLeft" ? -5 : 5)
            : false;
      if (handled) e.preventDefault();
    }
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, []);
  const active = stages.some((s) => ACTIVE.has(s.status));
  const attention = stages.filter((s) => s.status === "failed" || s.status === "blocked").length;
  const profileName = latestConfig(runs.data?.runs ?? undefined)?.profile;
  const platformName = t(`platform.${d.platform}`, { defaultValue: d.platform });
  const external =
    d.platform === "youtube" || d.platform === "bilibili" || d.platform === "podcast";

  return (
    <div className="item">
      <nav className="item__crumbs" aria-label={t("item.breadcrumb")}>
        <Link to="/library">{t("pages.library.title")}</Link>
      </nav>
      <div className="item__head">
        <h1 className="item__title" lang={d.original_lang || undefined}>
          {title}
        </h1>
        <div className="item__actions">
          {d.platform === "subtitle" && (
            <Button onClick={() => setAttachMediaOpen(true)}>
              {t("item.actions.attachMedia")}
            </Button>
          )}
          <Button onClick={() => setRerunFrom("")}>{t("item.actions.rerun")}</Button>
          <a className="button button--outline" href={downloadUrl(id, "srt")} download>
            {t("item.actions.downloadSrt")}
          </a>
          {/* BND-R1：現行版本的字幕、筆記、章節、贊助片段與選中的畫面（API 沒有選擇產出種類的參數） */}
          <a
            className="button button--outline"
            href={apiPath("/api/items/{id}/bundle", { id })}
            download
          >
            {t("item.actions.exportBundle")}
          </a>
          {/* HSHR-R2：本機檔案不能分享，不顯示按鈕 */}
          {external && <Button onClick={() => setHubOpen(true)}>{t("hub.share.open")}</Button>}
          {active && (
            <Button onClick={() => setCancelOpen(true)}>{t("item.actions.cancel")}</Button>
          )}
          <ReadStateButton id={id} state={d.read_state} />
          {/* pages.md §4：「更多」選單（位在匯出之後）放刪除 */}
          <MoreMenu
            items={[
              {
                label: t("item.actions.delete"),
                danger: true,
                onSelect: () => setDeleteOpen(true),
              },
            ]}
          />
        </div>
      </div>
      <dl className="item__meta">
        {d.channel_id && (
          <div>
            <dt>{t("item.meta.channel")}</dt>
            <dd>
              {/* 連到依頻道篩選的媒體庫（同媒體庫列的點頻道）；可及名稱包含可見的頻道名稱 */}
              <Link
                to="/library"
                search={{ channel: d.channel_id }}
                aria-label={t("library.filterChannel", { channel: channelName })}
                title={channelName !== d.channel_id ? d.channel_id : undefined}
              >
                {channelName}
              </Link>
            </dd>
          </div>
        )}
        <div>
          <dt>{t("item.meta.platform")}</dt>
          <dd>
            {external && d.url ? (
              <a href={d.url} target="_blank" rel="noreferrer noopener">
                {t("item.meta.openOn", { platform: platformName })}
              </a>
            ) : (
              platformName
            )}
          </dd>
        </div>
        {d.published_at && (
          <div>
            <dt>{t("item.meta.published")}</dt>
            <dd className="num">{formatDate(d.published_at)}</dd>
          </div>
        )}
        <div>
          <dt>{t("item.meta.duration")}</dt>
          <dd className="num">
            {d.duration_s != null ? formatTimecode(d.duration_s) : t("library.durationUnknown")}
          </dd>
        </div>
        {d.original_lang && (
          <div>
            <dt>{t("item.meta.lang")}</dt>
            <dd>{d.original_lang}</dd>
          </div>
        )}
        {typeof profileName === "string" && profileName && (
          <div>
            <dt>{t("item.meta.profile")}</dt>
            <dd>{profileName}</dd>
          </div>
        )}
        {/* HSHR S23：現行的原始字幕來自 Hub 時，hub_origin 說明是誰的版本 */}
        {(d.hub_origin || (d.sources ?? []).find((s) => s.state === "used")) && (
          <div>
            <dt>{t("item.meta.source")}</dt>
            <dd>
              {d.hub_origin ||
              (d.sources ?? []).find((s) => s.state === "used")!.source === "hub" ? (
                <HubOrigin origin={d.hub_origin} />
              ) : (
                sourceLabel(t, (d.sources ?? []).find((s) => s.state === "used")!.source)
              )}
            </dd>
          </div>
        )}
        {/* BND N24：從 bundle 匯入（manifest 的字串不可信，純文字渲染；實例 ID 可能是空字串） */}
        {d.imported_from && (
          <div>
            <dt>{t("item.meta.imported")}</dt>
            <dd>
              {t("item.meta.importedFrom", {
                instance: d.imported_from.instance_id || t("item.meta.unknownInstance"),
                version: d.imported_from.app_version || "?",
                at: formatDateTime(d.imported_from.imported_at),
              })}
            </dd>
          </div>
        )}
        {d.attached_media && (
          <div>
            <dt>{t("item.meta.attachedMedia")}</dt>
            <dd>
              {(() => {
                const href = safeHttpUrl(d.attached_media.url);
                const label = t(`item.attachMedia.kinds.${d.attached_media.kind}`, {
                  defaultValue: d.attached_media.kind,
                });
                return href ? (
                  <a href={href} target="_blank" rel="noreferrer noopener">
                    {label}
                  </a>
                ) : (
                  label
                );
              })()}
            </dd>
          </div>
        )}
      </dl>
      <HubShares shares={d.hub_shares} />

      <BetterSource
        better={d.better_source}
        reprobe={d.reprobe}
        onRerun={() => setRerunFrom("transcript")}
      />

      <SummaryBlock
        summary={d.summary}
        awaiting={awaitingStage}
        busy={continueItem.isPending}
        onContinue={() => continueItem.mutate()}
        onCancel={() => setCancelOpen(true)}
      />

      <StatusBand
        variant="full"
        className="item__band"
        stages={bands}
        label={t("item.band.label")}
        durationS={d.duration_s}
        position={time}
        onSeek={seek}
        formatTime={formatTimecode}
        valueText={(tc) => t("item.band.valueText", { time: tc })}
        describeTime={describeTime}
        describeLang={hoverCues.data?.lang}
        track={
          <>
            <DensityTrack values={densityValues} />
            <ChapterTrack
              chapters={chapters}
              durationS={d.duration_s}
              baseline={!densityValues.length}
            />
          </>
        }
        describedBy={bandDesc ? bandDescId : undefined}
        marks={marks}
        chapterAt={chapterAt}
        onShiftStep={(dir) => {
          const to = chapterTarget(chapterStarts, time, dir);
          if (to !== undefined) seek(to);
        }}
        selection={range}
        onSelectRange={(from, to) => setRange({ from, to })}
      />
      {bandDesc && (
        <p id={bandDescId} className="visually-hidden">
          {bandDesc}
        </p>
      )}
      {range && (
        <RangeBar
          range={range}
          cues={hoverCues.data?.cues}
          onClear={() => setRange(null)}
          onRecorrect={canRecorrect ? () => void recorrect(range) : undefined}
          recorrecting={recorrecting}
        />
      )}

      <p className="visually-hidden" aria-live="polite">
        {announcement}
      </p>

      <div className="item__body">
        <div className="item__player">
          <Player
            ref={player}
            itemId={id}
            platform={d.platform}
            externalId={d.external_id}
            part={d.part}
            title={title}
            start={search.t}
            onTime={setTime}
            attachedMedia={d.attached_media}
          />
          <ChapterList chapters={chapters} time={time} onSeek={seek} />
        </div>
        <div className="item__tabs">
          <Tabs
            tab={tab}
            onChange={(next) => setSearch({ tab: next }, true)}
            labels={{
              subtitles: t("item.tabs.subtitles"),
              frames: t("item.tabs.frames"),
              note: t("item.tabs.note"),
              stages: attention
                ? t("item.tabs.stagesAttention", { count: attention })
                : t("item.tabs.stages"),
              runs: t("item.tabs.runs"),
              outputs: t("item.tabs.outputs"),
            }}
          />
          <div
            className="item__panel"
            role="tabpanel"
            id={`panel-${tab}`}
            aria-labelledby={`tab-${tab}`}
          >
            {tab === "subtitles" &&
              (mode ? (
                <CueList
                  itemId={id}
                  mode={mode}
                  modes={modes}
                  onModeChange={(m) => setSearch({ mode: m }, true)}
                  originalVariant={originalVariant}
                  targetLangs={targets}
                  correctDone={correctDone}
                  proofreadDone={proofreadDone}
                  currentTime={time}
                  onSeek={seek}
                />
              ) : (
                <p className="secondary">{t("item.cues.notYet")}</p>
              ))}
            {tab === "frames" && <FramesPanel itemId={id} onSeek={seek} />}
            {tab === "note" && (
              <NotePanel
                itemId={id}
                itemUrl={d.url || undefined}
                onSeek={seek}
                onRegenerate={() => setRerunFrom("note")}
              />
            )}
            {tab === "stages" && (
              <StagePanel
                stages={stages}
                runs={runs.data?.runs ?? undefined}
                handlers={{ onAction, onShowRuns: showRuns }}
              />
            )}
            {tab === "runs" && (
              <>
                <RunsPanel
                  runs={runs.data?.runs ?? undefined}
                  isPending={runs.isPending}
                  error={runs.error}
                  onRetry={() => void runs.refetch()}
                />
                <VersionsSection itemId={id} />
              </>
            )}
            {tab === "outputs" && (
              <OutputsPanel
                itemId={id}
                outputs={outputs.data?.outputs ?? undefined}
                isPending={outputs.isPending}
                error={outputs.error}
                onRetry={() => void outputs.refetch()}
                hasTranslation={modes.includes("translated")}
                currentTime={time}
                originalLang={d.original_lang || undefined}
                preferredTargetLang={targets[0]}
              />
            )}
          </div>
        </div>
      </div>

      <RerunDialog
        open={rerunFrom !== null}
        onOpenChange={(o) => {
          if (o) return;
          setRerunFrom(null);
          setRerunChunks(undefined);
        }}
        itemId={id}
        from={rerunFrom || undefined}
        chunks={rerunFrom === "correct" ? rerunChunks : undefined}
        stages={stages.map((s) => s.stage)}
        estimate={
          d.better_source
            ? { from: BETTER_SOURCE_FROM, usd: d.better_source.estimate_usd ?? null }
            : undefined
        }
      />
      <CookieDialog
        open={cookieOpen}
        onOpenChange={setCookieOpen}
        platform={d.platform}
        itemId={id}
      />
      <CancelDialog open={cancelOpen} onOpenChange={setCancelOpen} itemId={id} />
      <DeleteDialog open={deleteOpen} onOpenChange={setDeleteOpen} itemId={id} title={title} />
      {d.platform === "subtitle" && (
        <AttachMediaDialog
          open={attachMediaOpen}
          onOpenChange={setAttachMediaOpen}
          itemId={id}
          attachedMedia={d.attached_media}
        />
      )}
      {hubOpen && (
        <Suspense fallback={null}>
          <HubShareDialog
            item={d}
            targets={targets}
            hasEdited={hasEdited}
            open={hubOpen}
            onOpenChange={setHubOpen}
          />
        </Suspense>
      )}
    </div>
  );
}

function Tabs({
  tab,
  onChange,
  labels,
}: {
  tab: ItemTab;
  onChange: (t: ItemTab) => void;
  labels: Record<ItemTab, string>;
}) {
  const { t } = useTranslation();
  const refs = useRef<Partial<Record<ItemTab, HTMLButtonElement | null>>>({});
  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const i = ITEM_TABS.indexOf(tab);
    const next = {
      ArrowRight: ITEM_TABS[(i + 1) % ITEM_TABS.length],
      ArrowLeft: ITEM_TABS[(i - 1 + ITEM_TABS.length) % ITEM_TABS.length],
      Home: ITEM_TABS[0],
      End: ITEM_TABS[ITEM_TABS.length - 1],
    }[e.key];
    if (!next) return;
    e.preventDefault();
    onChange(next);
    refs.current[next]?.focus();
  }
  return (
    <div className="tabs" role="tablist" aria-label={t("item.tabs.label")} onKeyDown={onKeyDown}>
      {ITEM_TABS.map((k) => (
        <button
          key={k}
          ref={(el) => void (refs.current[k] = el)}
          type="button"
          role="tab"
          id={`tab-${k}`}
          aria-selected={k === tab}
          aria-controls={`panel-${k}`}
          tabIndex={k === tab ? 0 : -1}
          className="tabs__tab"
          onClick={() => onChange(k)}
        >
          {labels[k]}
        </button>
      ))}
    </div>
  );
}
