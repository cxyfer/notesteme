// 登入頁的背景（docs/ui/pages.md §13）：產品自己的時間帶，播放頭貫穿整個視窗，玻璃卡片壓在上面。
// Client 與 Hub 共用，兩邊都 lazy 載入（以檔案路徑匯入，不經過 @shared 的 index）。
// 純裝飾：aria-hidden、不能聚焦、不接收指標事件；畫的是固定的示意資料，登入前不露出任何實際內容，
// 所以不呼叫任何 API。也沒有「處理中」之類會動的狀態。
// viewBox 等於量到的像素大小（ResizeObserver 重新量），文字與三角形不會被拉伸。
import { useLayoutEffect, useMemo, useRef, useState } from "react";

/** 量不到大小（第一次排版前、jsdom）時用的大小 */
const FALLBACK = { w: 1280, h: 800 };
/** 這個寬度以下改用手機的配置：時間帶往上移到玻璃上緣的後方 */
export const BACKDROP_MOBILE_MAX = 520;
/** 與 login-glass.css 的 @media 同一個依據（視窗寬度）：Hub 的 .main 有左右留白、桌面有傳統捲軸時，容器寬度與視窗寬度不同 */
export const BACKDROP_MOBILE_QUERY = `(max-width: ${BACKDROP_MOBILE_MAX}px)`;

// 示意資料：一部 10 分鐘的影音，字幕與分段完成、校正做到 5:30、翻譯還沒開始。
const MINUTES = 10;
const CHAPTERS = [0.12, 0.31, 0.47, 0.66, 0.84];
const FRAMES = [0.08, 0.27, 0.43, 0.62, 0.79, 0.93];
const CORRECTED = 0.5;
const PLAYHEAD = 0.55;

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
export interface BackdropGeometry {
  width: number;
  height: number;
  /** 時間軸刻度（y 是刻度線的上下端與文字的基線） */
  ticks: BackdropTick[];
  tickTop: number;
  tickBottom: number;
  labelY: number;
  track: { x: number; y: number; width: number; height: number };
  /** 說話密度的面積輪廓（path d） */
  density: string;
  chapters: number[];
  bandHeight: number;
  bands: BackdropBand[];
  pending: BackdropPending[];
  /** 關鍵畫面的三角形（path d） */
  frames: string[];
  playheadX: number;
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
  let s = seed;
  return () => (s = (s * 16807) % 2147483647) / 2147483647;
}

const r1 = (n: number) => Math.round(n * 10) / 10;

/** 依容器大小算出背景時間帶的幾何（純函式，測試也用它） */
export function backdropGeometry(
  width: number,
  height: number,
  layout: BackdropLayout = {},
): BackdropGeometry {
  const W = Math.max(1, Math.round(width));
  const H = Math.max(1, Math.round(height));
  const mobile = layout.mobile ?? W <= BACKDROP_MOBILE_MAX;
  // 時間帶的垂直位置：桌面在中央，手機在玻璃上緣的後方（.login 在手機上 padding-top: 34dvh；
  // 量不到時以 34% 高度估計，只有 .login 與視窗同高時才準）
  const bandH = mobile ? 150 : 170;
  const mid = mobile ? (layout.mid ?? H * 0.34) : H / 2;
  const top = mid - bandH / 2 - 20;
  const base = top + bandH;
  // 極窄時邊距不超過寬度的 1/4，座標不會跑到畫面外
  const pad = Math.min(mobile ? 16 : 32, Math.floor(W / 4));
  const X = (t: number) => pad + t * (W - 2 * pad);

  const ticks: BackdropTick[] = [];
  for (let m = 0; m <= MINUTES; m++) {
    const labeled = m % (mobile ? 5 : 2) === 0;
    ticks.push({
      x: r1(X(m / MINUTES)),
      anchor: m === 0 ? "start" : m === MINUTES ? "end" : "middle",
      ...(labeled ? { label: `${String(m).padStart(2, "0")}:00` } : {}),
    });
  }

  // 說話密度：平滑的面積輪廓；沉默的地方輪廓下降
  const rnd = seeded(7);
  const N = mobile ? 60 : 120;
  const pts: [number, number][] = [];
  for (let i = 0; i <= N; i++) {
    const t = i / N;
    let v =
      0.55 +
      0.22 * Math.sin(t * 9.1) +
      0.14 * Math.sin(t * 23.7 + 1.3) +
      (rnd() - 0.5) * 0.18;
    if (t > 0.18 && t < 0.22) v *= 0.25;
    if (t > 0.71 && t < 0.74) v *= 0.35;
    pts.push([
      r1(X(t)),
      r1(base - Math.max(0.06, Math.min(0.98, v)) * (base - top - 8)),
    ]);
  }
  let density = `M${r1(X(0))} ${r1(base)} L${pts[0]![0]} ${pts[0]![1]}`;
  for (let i = 1; i < pts.length; i++) {
    const [x0, y0] = pts[i - 1]!;
    const [x1, y1] = pts[i]!;
    const cx = r1((x0 + x1) / 2);
    density += ` C${cx} ${y0} ${cx} ${y1} ${x1} ${y1}`;
  }
  density += ` L${r1(X(1))} ${r1(base)} Z`;

  // 步驟帶：字幕、分段完成；校正處理到 5:30；翻譯未開始
  const bandHeight = 6;
  const row = (i: number) => r1(base + 12 + i * (bandHeight + 5));
  const full = r1(X(1) - X(0));
  const bands: BackdropBand[] = [
    { kind: "done", x: r1(X(0)), y: row(0), width: full },
    { kind: "done", x: r1(X(0)), y: row(1), width: full },
    { kind: "done", x: r1(X(0)), y: row(2), width: r1(X(CORRECTED) - X(0)) },
    {
      kind: "active",
      x: r1(X(CORRECTED)),
      y: row(2),
      width: r1(X(PLAYHEAD) - X(CORRECTED)),
    },
  ];
  const pending: BackdropPending[] = [
    { x1: r1(X(PLAYHEAD) + 6), x2: r1(X(1)), y: r1(row(2) + bandHeight / 2) },
    { x1: r1(X(0)), x2: r1(X(1)), y: r1(row(3) + bandHeight / 2) },
  ];

  const frames = FRAMES.map((t) => {
    const x = r1(X(t));
    return `M${r1(x - 5)} ${r1(top - 7)} L${r1(x + 5)} ${r1(top - 7)} L${x} ${r1(top + 1)} Z`;
  });

  return {
    width: W,
    height: H,
    ticks,
    tickTop: r1(top - 14),
    tickBottom: r1(top - 8),
    labelY: r1(top - 20),
    track: { x: r1(X(0)), y: r1(top), width: full, height: r1(base - top) },
    density,
    chapters: CHAPTERS.map((t) => r1(X(t))),
    bandHeight,
    bands,
    pending,
    frames,
    playheadX: Math.round(X(PLAYHEAD)),
  };
}

interface Measured {
  w: number;
  h: number;
  mobile?: boolean;
  mid?: number;
}

/** 登入頁背景的時間帶：純裝飾，不能聚焦、不能點，也不被讀出。 */
export function LoginBackdrop() {
  const ref = useRef<HTMLDivElement>(null);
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
          : { w, h, mobile, mid },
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
      backdropGeometry(size.w, size.h, { mobile: size.mobile, mid: size.mid }),
    [size],
  );

  return (
    <div className="login__backdrop" ref={ref} aria-hidden="true">
      <svg viewBox={`0 0 ${g.width} ${g.height}`} focusable="false">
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
          rx={2}
        />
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
        {g.frames.map((d) => (
          <path key={d} className="login__frame" d={d} />
        ))}
        {/* 播放頭：貫穿整個視窗，玻璃外清楚、玻璃內被模糊 */}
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
      </svg>
    </div>
  );
}
