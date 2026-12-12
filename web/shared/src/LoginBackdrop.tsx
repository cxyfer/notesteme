// 登入頁的背景（docs/ui/pages.md §13）：滿版多軌時間帶，播放頭貫穿整個視窗並緩慢走帶，玻璃卡片壓在上面。
// Client 與 Hub 共用，兩邊都 lazy 載入（以檔案路徑匯入，不經過 @shared 的 index）。
// 純裝飾：aria-hidden、不能聚焦、不接收指標事件；畫的是固定的示意資料，登入前不露出任何實際內容，
// 所以不呼叫任何 API。所有動態只動畫 transform／opacity，prefers-reduced-motion 或暫停時立即靜止。
// viewBox 等於量到的像素大小（ResizeObserver 重新量），文字與三角形不會被拉伸。
import {
  useId,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type CSSProperties,
} from "react";

/** 量不到大小（第一次排版前、jsdom）時用的大小 */
const FALLBACK = { w: 1280, h: 800 };
/** 這個寬度以下改用手機的配置：主時間帶往上移到玻璃上緣的後方 */
export const BACKDROP_MOBILE_MAX = 520;
/** 與 login-glass.css 的 @media 同一個依據（視窗寬度）：Hub 的 .main 有左右留白、桌面有傳統捲軸時，容器寬度與視窗寬度不同 */
export const BACKDROP_MOBILE_QUERY = `(max-width: ${BACKDROP_MOBILE_MAX}px)`;

// 主軌道的示意資料：一部 10 分鐘的影音，字幕與分段完成、校正做到 5:30、翻譯還沒開始。
const MINUTES = 10;
const CHAPTERS = [0.12, 0.31, 0.47, 0.66, 0.84];
const FRAMES = [0.08, 0.27, 0.43, 0.62, 0.79, 0.93];
const CORRECTED = 0.5;
const PLAYHEAD = 0.55;
/** 避免異常視窗高度造成過多軌道 */
const MAX_SIDE_LANES = 8;

export interface BackdropTick {
  x: number;
  label?: string;
  anchor: "start" | "middle" | "end";
}
export interface BackdropBand {
  kind: "done" | "active";
  x: number;
  y: number;
  width: number;
}
export interface BackdropPending {
  x1: number;
  x2: number;
  y: number;
}
export interface BackdropLane {
  /** 相對主軌道的列偏移（負數在上方、正數在下方） */
  offset: number;
  /** 距離主軌道的層級（1 最接近、3 最遠） */
  tier: 1 | 2 | 3;
  /** 視差走帶的單循環秒數 */
  durationS: number;
  /** 負延遲比例（0..1），錯開各軌初始相位 */
  phase: number;
  track: { x: number; y: number; width: number; height: number };
  density: string;
  chapters: number[];
  frames: string[];
  bandHeight: number;
  bands: BackdropBand[];
  pending: BackdropPending[];
}
export interface BackdropGeometry {
  width: number;
  height: number;
  /** 時間軸刻度（y 是刻度線的上下端與文字的基線） */
  ticks: BackdropTick[];
  /** 貫穿滿版高度的細微時間基準線 */
  gridLines: number[];
  tickTop: number;
  tickBottom: number;
  labelY: number;
  track: { x: number; y: number; width: number; height: number };
  /** 說話密度的面積輪廓（週期性無縫，path d） */
  density: string;
  chapters: number[];
  bandHeight: number;
  bands: BackdropBand[];
  pending: BackdropPending[];
  /** 關鍵畫面的三角形（path d） */
  frames: string[];
  playheadX: number;
  /** 上下鋪滿視窗的輔助時間帶軌道 */
  lanes: BackdropLane[];
}

/** 版面的實際狀態（由元件量測）；省略時以容器寬度與高度推算 */
export interface BackdropLayout {
  /** 是否套用手機配置（CSS 的 @media 是否成立） */
  mobile?: boolean;
  /** 手機配置時時間帶的中線，等於 .login 實際算出的 padding-top（玻璃卡片的上緣） */
  mid?: number;
}

/** 固定種子的亂數（Park–Miller）：每次畫出來都一樣 */
function seeded(seed: number) {
  let s = Math.abs(Math.floor(seed)) % 2147483647 || 1;
  return () => (s = (s * 16807) % 2147483647) / 2147483647;
}

const r1 = (n: number) => Math.round(n * 10) / 10;

/** 週期性圓周距離（t 與 c 都在 [0, 1)），讓凹槽在邊界也無縫銜接 */
function wrapDist(t: number, c: number) {
  const d = Math.abs(t - c);
  return Math.min(d, 1 - d);
}

/** 產生首尾高度與斜率連續的說話密度面積輪廓（[0, width] 無縫拼接） */
function buildPeriodicDensity(
  width: number,
  top: number,
  base: number,
  segments: number,
  seed: number,
  dips: readonly [center: number, halfWidth: number, depth: number][],
) {
  const rnd = seeded(seed);
  const p1 = rnd() * Math.PI * 2;
  const p2 = rnd() * Math.PI * 2;
  const p3 = rnd() * Math.PI * 2;
  const p4 = rnd() * Math.PI * 2;
  const f1 = 2 + Math.floor(rnd() * 2); // 2..3
  const f2 = 5 + Math.floor(rnd() * 3); // 5..7
  const f3 = 10 + Math.floor(rnd() * 4); // 10..13
  const f4 = 17 + Math.floor(rnd() * 5); // 17..21
  const span = Math.max(4, base - top - 8);
  const pts: [number, number][] = [];

  for (let i = 0; i <= segments; i++) {
    const t = i / segments;
    const th = t * Math.PI * 2;
    let v =
      0.54 +
      0.19 * Math.sin(th * f1 + p1) +
      0.13 * Math.sin(th * f2 + p2) +
      0.08 * Math.sin(th * f3 + p3) +
      0.05 * Math.cos(th * f4 + p4);
    for (const [c, hw, depth] of dips) {
      const d = wrapDist(t, c) / hw;
      v *= 1 - depth * Math.exp(-d * d);
    }
    const clamped = Math.max(0.06, Math.min(0.95, v));
    pts.push([r1(t * width), r1(base - clamped * span)]);
  }

  let d = `M0 ${r1(base)} L${pts[0]![0]} ${pts[0]![1]}`;
  for (let i = 1; i < pts.length; i++) {
    const [x0, y0] = pts[i - 1]!;
    const [x1, y1] = pts[i]!;
    const cx = r1((x0 + x1) / 2);
    d += ` C${cx} ${y0} ${cx} ${y1} ${x1} ${y1}`;
  }
  d += ` L${r1(width)} ${r1(base)} Z`;
  return d;
}

/** 建立一條輔助時間帶軌道（滿寬 0..W，供背景上下鋪滿視窗） */
function buildAmbientLane(
  offset: number,
  top: number,
  trackH: number,
  width: number,
  mobile: boolean,
): BackdropLane {
  const abs = Math.abs(offset);
  const tier: 1 | 2 | 3 = abs === 1 ? 1 : abs === 2 ? 2 : 3;
  const seed = (offset > 0 ? offset * 37 + 19 : abs * 53 + 11) * 7;
  const rnd = seeded(seed);
  const base = top + trackH;
  const segments = mobile ? 48 : 96;
  const dips: [number, number, number][] = [
    [0.14 + rnd() * 0.16, 0.035, 0.72],
    [0.52 + rnd() * 0.24, 0.04, 0.65],
    [0.84 + rnd() * 0.1, 0.028, 0.55],
  ];
  const density = buildPeriodicDensity(width, top, base, segments, seed, dips);

  // 章節線（3–5 條）
  const chapterCount = mobile ? 3 : 4 + (abs % 2);
  const chapters: number[] = [];
  for (let i = 0; i < chapterCount; i++) {
    const frac = (i + 0.35 + rnd() * 0.4) / chapterCount;
    chapters.push(r1(frac * width));
  }

  // 關鍵畫面小三角（4–5 個）
  const frameCount = mobile ? 3 : 5;
  const frames: string[] = [];
  for (let i = 0; i < frameCount; i++) {
    const frac = (i + 0.25 + rnd() * 0.5) / frameCount;
    const x = r1(frac * width);
    frames.push(
      `M${r1(x - 4)} ${r1(top - 6)} L${r1(x + 4)} ${r1(top - 6)} L${x} ${r1(top + 1)} Z`,
    );
  }

  // 下方 2 條精簡步驟帶：每條軌道呈現不同的完成進度，像媒體庫的多部影音
  const bandHeight = 4;
  const row0 = r1(base + 8);
  const row1 = r1(base + 8 + bandHeight + 4);
  const progress = 0.28 + rnd() * 0.58;
  const doneEnd = r1(progress * width);
  const activeSpan = r1(
    Math.min(width - doneEnd, width * (0.06 + rnd() * 0.07)),
  );
  const bands: BackdropBand[] = [
    { kind: "done", x: 0, y: row0, width: r1(width) },
    { kind: "done", x: 0, y: row1, width: doneEnd },
  ];
  const pending: BackdropPending[] = [];
  if (abs === 1 && activeSpan > 8) {
    bands.push({ kind: "active", x: doneEnd, y: row1, width: activeSpan });
    if (doneEnd + activeSpan + 6 < width) {
      pending.push({
        x1: r1(doneEnd + activeSpan + 6),
        x2: r1(width),
        y: r1(row1 + bandHeight / 2),
      });
    }
  } else if (doneEnd + 6 < width) {
    pending.push({
      x1: r1(doneEnd + 6),
      x2: r1(width),
      y: r1(row1 + bandHeight / 2),
    });
  }

  // 越遠的軌道越沉緩，方向一致（往左緩慢走帶）避免眩暈
  const durations = [58, 76, 98];
  const durationS =
    durations[tier - 1]! + (offset > 0 ? 8 : 0) + Math.round(rnd() * 8);

  return {
    offset,
    tier,
    durationS,
    phase: r1(rnd()),
    track: { x: 0, y: r1(top), width: r1(width), height: r1(trackH) },
    density,
    chapters,
    frames,
    bandHeight,
    bands,
    pending,
  };
}

/** 依容器大小算出滿版多軌背景時間帶的幾何（純函式，測試也用它） */
export function backdropGeometry(
  width: number,
  height: number,
  layout: BackdropLayout = {},
): BackdropGeometry {
  const W = Math.max(1, Math.round(width));
  const H = Math.max(1, Math.round(height));
  const mobile = layout.mobile ?? W <= BACKDROP_MOBILE_MAX;
  // 主時間帶的垂直位置：桌面在中央，手機在玻璃上緣的後方（.login 在手機上 padding-top: 34dvh；
  // 量不到時以 34% 高度估計，只有 .login 與視窗同高時才準）
  const bandH = mobile ? 150 : 170;
  const mid = mobile ? (layout.mid ?? H * 0.34) : H / 2;
  const top = mid - bandH / 2 - 20;
  const base = top + bandH;
  // 時間刻度標籤保留安全邊距，文字不會貼邊被裁；軌道本身滿版 0..W
  const tickPad = Math.min(mobile ? 16 : 32, Math.floor(W / 4));
  const tickX = (t: number) => tickPad + t * (W - 2 * tickPad);
  const fullX = (t: number) => t * W;

  const ticks: BackdropTick[] = [];
  const gridLines: number[] = [];
  for (let m = 0; m <= MINUTES; m++) {
    const labeled = m % (mobile ? 5 : 2) === 0;
    const x = r1(tickX(m / MINUTES));
    ticks.push({
      x,
      anchor: m === 0 ? "start" : m === MINUTES ? "end" : "middle",
      ...(labeled ? { label: `${String(m).padStart(2, "0")}:00` } : {}),
    });
    if (labeled && m > 0 && m < MINUTES) gridLines.push(x);
  }

  // 主軌道說話密度：週期性平滑面積輪廓；沉默的地方輪廓下降，首尾無縫拼接供緩慢走帶
  const density = buildPeriodicDensity(W, top, base, mobile ? 60 : 120, 7, [
    [0.2, 0.032, 0.75],
    [0.725, 0.028, 0.65],
  ]);

  // 步驟帶：字幕、分段完成；校正處理到 5:30；翻譯未開始（滿版延展 0..W）
  const bandHeight = 6;
  const row = (i: number) => r1(base + 12 + i * (bandHeight + 5));
  const full = r1(W);
  const bands: BackdropBand[] = [
    { kind: "done", x: 0, y: row(0), width: full },
    { kind: "done", x: 0, y: row(1), width: full },
    { kind: "done", x: 0, y: row(2), width: r1(fullX(CORRECTED)) },
    {
      kind: "active",
      x: r1(fullX(CORRECTED)),
      y: row(2),
      width: r1(fullX(PLAYHEAD) - fullX(CORRECTED)),
    },
  ];
  const pending: BackdropPending[] = [
    {
      x1: r1(fullX(PLAYHEAD) + 6),
      x2: full,
      y: r1(row(2) + bandHeight / 2),
    },
    { x1: 0, x2: full, y: r1(row(3) + bandHeight / 2) },
  ];

  const frames = FRAMES.map((t) => {
    const x = r1(fullX(t));
    return `M${r1(x - 5)} ${r1(top - 7)} L${r1(x + 5)} ${r1(top - 7)} L${x} ${r1(top + 1)} Z`;
  });

  // 上下鋪滿整個視窗高度的輔助時間帶（燈箱／放映室多軌平鋪）
  const laneTrackH = mobile ? 84 : 104;
  const lanePitch = mobile ? 148 : 172;
  const lanes: BackdropLane[] = [];

  // 往上鋪滿直到超越頂緣（留足空間給輔助軌道的步驟帶與主軌道時間尺標，不重疊）
  const firstAboveBottom = top - 68;
  for (let i = 1; i <= MAX_SIDE_LANES; i++) {
    const laneTop = firstAboveBottom - laneTrackH - (i - 1) * lanePitch;
    lanes.push(buildAmbientLane(-i, laneTop, laneTrackH, W, mobile));
    if (laneTop + laneTrackH < 0) break;
  }
  lanes.reverse();

  // 往下鋪滿直到超越底緣
  const firstBelowTop = base + 80;
  for (let i = 1; i <= MAX_SIDE_LANES; i++) {
    const laneTop = firstBelowTop + (i - 1) * lanePitch;
    lanes.push(buildAmbientLane(i, laneTop, laneTrackH, W, mobile));
    if (laneTop > H) break;
  }

  return {
    width: W,
    height: H,
    ticks,
    gridLines,
    tickTop: r1(top - 14),
    tickBottom: r1(top - 8),
    labelY: r1(top - 20),
    track: { x: 0, y: r1(top), width: full, height: r1(base - top) },
    density,
    chapters: CHAPTERS.map((t) => r1(fullX(t))),
    bandHeight,
    bands,
    pending,
    frames,
    playheadX: Math.round(fullX(PLAYHEAD)),
    lanes,
  };
}

interface Measured {
  w: number;
  h: number;
  mobile?: boolean;
  mid?: number;
}

/** 登入頁滿版多軌時間帶背景：純裝飾，不能聚焦、不能點，也不被讀出。 */
export function LoginBackdrop() {
  const ref = useRef<HTMLDivElement>(null);
  const uid = useId();
  const [size, setSize] = useState<Measured>(FALLBACK);

  useLayoutEffect(() => {
    const el = ref.current;
    if (!el) return;
    const measure = () => {
      const w = Math.round(el.clientWidth);
      const h = Math.round(el.clientHeight);
      if (!(w > 0 && h > 0)) return;
      const mobile =
        typeof window.matchMedia === "function"
          ? window.matchMedia(BACKDROP_MOBILE_QUERY).matches
          : w <= BACKDROP_MOBILE_MAX;
      // 手機：卡片上緣＝.login 的 padding-top（34dvh），讀實際算出的值，Client 與 Hub 都對齊
      const pad = el.parentElement
        ? parseFloat(getComputedStyle(el.parentElement).paddingTop)
        : NaN;
      const mid = mobile && pad > 0 ? Math.round(pad) : undefined;
      setSize((s) =>
        s.w === w && s.h === h && s.mobile === mobile && s.mid === mid
          ? s
          : { w, h, mobile, ...(mid !== undefined ? { mid } : {}) },
      );
    };
    measure();
    // dvh 跟著網址列變動時 .login 不一定變大小（ResizeObserver 不觸發），padding-top 卻變了；斷點也以視窗寬度判斷
    window.addEventListener("resize", measure);
    const ro =
      typeof ResizeObserver === "undefined"
        ? undefined
        : new ResizeObserver(measure);
    ro?.observe(el);
    return () => {
      window.removeEventListener("resize", measure);
      ro?.disconnect();
    };
  }, []);

  const g = useMemo(
    () =>
      backdropGeometry(size.w, size.h, {
        ...(size.mobile !== undefined ? { mobile: size.mobile } : {}),
        ...(size.mid !== undefined ? { mid: size.mid } : {}),
      }),
    [size],
  );

  const activeBand = g.bands.find((b) => b.kind === "active");
  const playheadGlowId = `${uid}-ph-glow`;
  const activeClipId = `${uid}-active-clip`;
  const mainTileId = `${uid}-main-tile`;
  // 播放頭掃描幅度：左右各移動視窗寬度的 12%，經過玻璃卡片後方產生柔和折射
  const sweepPx = Math.round(g.width * 0.12);
  const rootStyle = {
    "--drift-w": `${g.width}px`,
    "--playhead-sweep": `${sweepPx}px`,
    "--active-w": `${activeBand ? Math.max(1, Math.round(activeBand.width)) : 64}px`,
  } as CSSProperties;

  return (
    <div
      className="login__backdrop"
      ref={ref}
      aria-hidden="true"
      style={rootStyle}
    >
      <svg viewBox={`0 0 ${g.width} ${g.height}`} focusable="false">
        <defs>
          <linearGradient id={playheadGlowId} x1="0" x2="1" y1="0" y2="0">
            <stop offset="0%" stopColor="var(--mark-now)" stopOpacity="0" />
            <stop offset="50%" stopColor="var(--mark-now)" stopOpacity="0.24" />
            <stop offset="100%" stopColor="var(--mark-now)" stopOpacity="0" />
          </linearGradient>
          {activeBand ? (
            <clipPath id={activeClipId}>
              <rect
                x={activeBand.x}
                y={activeBand.y}
                width={activeBand.width}
                height={g.bandHeight}
                rx={2}
              />
            </clipPath>
          ) : null}
        </defs>

        {/* 滿版燈箱垂直時間基準格線 */}
        <g className="login__grid">
          {g.gridLines.map((x) => (
            <line key={x} x1={x} x2={x} y1={0} y2={g.height} />
          ))}
        </g>

        {/* 上下鋪滿視窗的輔助時間帶軌道（視差緩慢走帶） */}
        {g.lanes.map((lane) => {
          const tileId = `${uid}-lane-${lane.offset}`;
          const driftStyle = {
            "--drift-dur": `${lane.durationS}s`,
            "--drift-delay": `${-Math.round(lane.durationS * lane.phase)}s`,
          } as CSSProperties;
          return (
            <g
              key={lane.offset}
              className={`login__lane login__lane--t${lane.tier}`}
            >
              <rect
                className="login__lane-track"
                x={lane.track.x}
                y={lane.track.y}
                width={lane.track.width}
                height={lane.track.height}
              />
              <g className="login__drift" style={driftStyle}>
                <g id={tileId}>
                  <path className="login__lane-density" d={lane.density} />
                  {lane.chapters.map((x) => (
                    <line
                      key={x}
                      className="login__lane-chapter"
                      x1={x}
                      x2={x}
                      y1={lane.track.y}
                      y2={lane.track.y + lane.track.height}
                    />
                  ))}
                  {lane.frames.map((d) => (
                    <path key={d} className="login__lane-frame" d={d} />
                  ))}
                </g>
                <use href={`#${tileId}`} x={g.width} />
              </g>
              {lane.bands.map((b) => (
                <rect
                  key={`${b.kind}-${b.y}-${b.x}`}
                  className={`login__lane-band login__lane-band--${b.kind}`}
                  x={b.x}
                  y={b.y}
                  width={b.width}
                  height={lane.bandHeight}
                  rx={1.5}
                />
              ))}
              {lane.pending.map((p) => (
                <line
                  key={p.y}
                  className="login__lane-pending"
                  x1={p.x1}
                  x2={p.x2}
                  y1={p.y}
                  y2={p.y}
                />
              ))}
            </g>
          );
        })}

        {/* 主軌道：時間尺標固定在焦點位置，波形與章節緩慢無縫滑動 */}
        <g className="login__axis">
          {g.ticks.map((t) => (
            <line
              key={t.x}
              x1={t.x}
              x2={t.x}
              y1={g.tickTop}
              y2={g.tickBottom}
            />
          ))}
          {g.ticks.map((t) =>
            t.label ? (
              <text key={t.x} x={t.x} y={g.labelY} textAnchor={t.anchor}>
                {t.label}
              </text>
            ) : null,
          )}
        </g>
        <rect
          className="login__track"
          x={g.track.x}
          y={g.track.y}
          width={g.track.width}
          height={g.track.height}
        />
        <g className="login__drift login__drift--main">
          <g id={mainTileId}>
            <path className="login__density" d={g.density} />
            {g.chapters.map((x) => (
              <line
                key={x}
                className="login__chapter"
                x1={x}
                x2={x}
                y1={g.track.y}
                y2={g.track.y + g.track.height}
              />
            ))}
            {g.frames.map((d) => (
              <path key={d} className="login__frame" d={d} />
            ))}
          </g>
          <use href={`#${mainTileId}`} x={g.width} />
        </g>
        {g.bands.map((b) => (
          <rect
            key={`${b.kind}-${b.y}-${b.x}`}
            className={`login__band login__band--${b.kind}`}
            x={b.x}
            y={b.y}
            width={b.width}
            height={g.bandHeight}
            rx={2}
          />
        ))}
        {/* 處理中步驟帶的顯影光掃（transform only） */}
        {activeBand ? (
          <g clipPath={`url(#${activeClipId})`}>
            <rect
              className="login__develop"
              x={activeBand.x}
              y={activeBand.y}
              width={Math.max(12, Math.round(activeBand.width * 0.45))}
              height={g.bandHeight}
            />
          </g>
        ) : null}
        {g.pending.map((p) => (
          <line
            key={p.y}
            className="login__pending"
            x1={p.x1}
            x2={p.x2}
            y1={p.y}
            y2={p.y}
          />
        ))}

        {/* 播放頭：貫穿整個視窗並緩慢水平掃過，玻璃外清楚、玻璃內透出流動折射 */}
        <g className="login__playhead-group">
          <rect
            className="login__playhead-glow"
            x={g.playheadX - 18}
            y={0}
            width={36}
            height={g.height}
            fill={`url(#${playheadGlowId})`}
          />
          <rect
            className="login__playhead-edge"
            x={g.playheadX - 2}
            y={0}
            width={4}
            height={g.height}
          />
          <rect
            className="login__playhead"
            x={g.playheadX - 1}
            y={0}
            width={2}
            height={g.height}
          />
        </g>
      </svg>
    </div>
  );
}
