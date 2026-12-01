// 登入頁玻璃的對比計算（只給 Client／Hub 的 src/styles/contrast.test.ts 用，不會被頁面匯入）。
// jsdom 不排版、axe 的 color-contrast 也算不了 backdrop-filter，所以從 CSS 讀出實際的值自己疊色：
// 玻璃（--glass-fill）疊在「最壞的背景色」上——背景時間帶裡可能出現在文字後方、與文字色差最小的顏色：
//   淺色：Ink（完成中的步驟帶 --state-done、播放頭的邊）；深色：Paper（步驟帶）與 Cue（播放頭）。
// 保守估計：不算模糊（大片純色在背後時模糊不會稀釋它）；backdrop-filter 的 saturate() 在 sRGB 與 linearRGB
// 各算一次取較差的；深色的指標柔光（soft-light）用一般疊色估上限（淺色的柔光是白色，只會讓字更清楚，不算）。

type RGB = [number, number, number];
interface Paint {
  rgb: RGB;
  alpha: number;
}

export interface GlassCase {
  theme: "light" | "dark";
  what: string;
  ratio: number;
  min: number;
}

const toLin = (v: number) => {
  const c = v / 255;
  return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4;
};
const fromLin = (v: number) =>
  255 * (v <= 0.0031308 ? 12.92 * v : 1.055 * v ** (1 / 2.4) - 0.055);

function luminance([r, g, b]: RGB) {
  return 0.2126 * toLin(r) + 0.7152 * toLin(g) + 0.0722 * toLin(b);
}
export function contrastRatio(a: RGB, b: RGB) {
  const [x, y] = [luminance(a), luminance(b)].sort((p, q) => q - p) as [
    number,
    number,
  ];
  return (x + 0.05) / (y + 0.05);
}
function over(fg: Paint, bg: RGB): RGB {
  return fg.rgb.map((c, i) => fg.alpha * c + (1 - fg.alpha) * bg[i]!) as RGB;
}
/** CSS saturate() 的矩陣（Filter Effects 1）；linear 時在 linearRGB 計算 */
function saturate(c: RGB, s: number, linear: boolean): RGB {
  const [r, g, b] = (linear ? c.map(toLin) : c.map((v) => v / 255)) as RGB;
  const out = [
    (0.213 + 0.787 * s) * r + (0.715 - 0.715 * s) * g + (0.072 - 0.072 * s) * b,
    (0.213 - 0.213 * s) * r + (0.715 + 0.285 * s) * g + (0.072 - 0.072 * s) * b,
    (0.213 - 0.213 * s) * r + (0.715 - 0.715 * s) * g + (0.072 + 0.928 * s) * b,
  ].map((v) => Math.min(1, Math.max(0, v)));
  return (linear ? out.map(fromLin) : out.map((v) => v * 255)) as RGB;
}

function hex(h: string): RGB {
  return [1, 3, 5].map((i) => parseInt(h.slice(i, i + 2), 16)) as RGB;
}
function paint(src: string, palette: (name: string) => RGB): Paint {
  const s = src.trim();
  const v = /^var\(--color-([\w-]+)\)$/.exec(s);
  if (v) return { rgb: palette(v[1]!), alpha: 1 };
  if (/^#[0-9a-f]{6}$/i.test(s)) return { rgb: hex(s), alpha: 1 };
  const m = /^rgb\((\d+) (\d+) (\d+)(?: \/ ([\d.]+))?\)$/.exec(s);
  if (m) return { rgb: [+m[1]!, +m[2]!, +m[3]!], alpha: m[4] ? +m[4] : 1 };
  throw new Error(`看不懂的顏色：${s}`);
}

/**
 * tokensCss：該 app 的 tokens.css（原色）；baseCss：該 app 的 base.css（.login 的玻璃 token）；
 * glassCss：web/shared/src/login-glass.css（backdrop-filter）。
 */
export function glassContrastCases(
  tokensCss: string,
  baseCss: string,
  glassCss: string,
) {
  const palette = (name: string): RGB => {
    const m = new RegExp(`--color-${name}:\\s*(#[0-9a-f]{6})`, "i").exec(
      tokensCss,
    );
    if (!m) throw new Error(`tokens.css 沒有 --color-${name}`);
    return hex(m[1]!);
  };
  const block = /\.login\s*\{([^}]*--glass-fill[^}]*)\}/.exec(
    baseCss.replace(/\/\*[\s\S]*?\*\//g, ""),
  );
  if (!block) throw new Error("base.css 的 .login 沒有玻璃 token");
  const token = (name: string): [Paint, Paint] => {
    const m = new RegExp(
      `--${name}:\\s*light-dark\\(((?:rgb\\([^)]*\\)|[^,()])+),\\s*((?:rgb\\([^)]*\\)|[^,()])+)\\)`,
    ).exec(block[1]!);
    if (!m) throw new Error(`.login 沒有 --${name}: light-dark(…)`);
    return [paint(m[1]!, palette), paint(m[2]!, palette)];
  };

  // 帶前綴與不帶前綴的 backdrop-filter 要一樣（none 除外），而且只能有 blur() 與 saturate()
  const filters = new Set(
    [...glassCss.matchAll(/^\s*(?:-webkit-)?backdrop-filter:\s*([^;]+);/gm)]
      .map((m) => m[1]!.trim())
      .filter((v) => v !== "none"),
  );
  if (filters.size !== 1)
    throw new Error(`backdrop-filter 不一致：${[...filters].join(" | ")}`);
  const [filter] = [...filters] as [string];
  if (filter.replace(/(blur|saturate)\([^)]*\)/g, "").trim() !== "")
    throw new Error(`backdrop-filter 有未模擬的濾鏡：${filter}`);
  const sat = Number(/saturate\(([\d.]+)\)/.exec(filter)?.[1] ?? 1);

  const fill = token("glass-fill");
  const control = token("glass-control");
  const edge = token("glass-edge");
  const glow = token("glass-glow");
  const secondary = token("on-glass-secondary");
  const failed = token("on-glass-failed");

  const cases: GlassCase[] = [];
  const themes = [
    {
      theme: "light" as const,
      i: 0,
      worst: ["ink"],
      text: palette("ink"),
      focus: palette("ink"),
      opaque: palette("sheet"),
    },
    {
      theme: "dark" as const,
      i: 1,
      worst: ["paper", "cue"],
      text: palette("paper"),
      focus: palette("cue"),
      opaque: palette("panel"),
    },
  ];
  for (const t of themes) {
    const min: Record<string, { ratio: number; need: number }> = {};
    const put = (what: string, ratio: number, need: number) => {
      if (!min[what] || ratio < min[what].ratio) min[what] = { ratio, need };
    };
    for (const name of t.worst)
      for (const linear of [false, true]) {
        const behind = saturate(palette(name), sat, linear);
        let glass = over(fill[t.i]!, behind);
        if (t.theme === "dark") glass = over(glow[1], glass);
        const well = over(control[t.i]!, glass);
        put("主要文字於玻璃", contrastRatio(t.text, glass), 4.5);
        put(
          "--on-glass-secondary 於玻璃",
          contrastRatio(secondary[t.i]!.rgb, glass),
          4.5,
        );
        put(
          "--on-glass-failed 於玻璃",
          contrastRatio(failed[t.i]!.rgb, glass),
          4.5,
        );
        put("主要文字於欄位／玻璃按鈕", contrastRatio(t.text, well), 4.5);
        put(
          "--on-glass-secondary 於欄位（倒數按鈕、顯示密碼）",
          contrastRatio(secondary[t.i]!.rgb, well),
          4.5,
        );
        put(
          "--glass-edge 於玻璃（欄位、按鈕的邊框）",
          contrastRatio(edge[t.i]!.rgb, glass),
          3,
        );
        put("--glass-edge 於欄位內側", contrastRatio(edge[t.i]!.rgb, well), 3);
        put("焦點框於玻璃", contrastRatio(t.focus, glass), 3);
      }
    // 減少透明效果、不支援 backdrop-filter：不透明的 Sheet／Panel
    put(
      "--on-glass-secondary 於不透明卡片",
      contrastRatio(secondary[t.i]!.rgb, t.opaque),
      4.5,
    );
    put(
      "--on-glass-failed 於不透明卡片",
      contrastRatio(failed[t.i]!.rgb, t.opaque),
      4.5,
    );
    put(
      "--glass-edge 於不透明卡片",
      contrastRatio(edge[t.i]!.rgb, t.opaque),
      3,
    );
    for (const [what, v] of Object.entries(min))
      cases.push({
        theme: t.theme,
        what,
        ratio: Math.round(v.ratio * 100) / 100,
        min: v.need,
      });
  }
  return {
    cases,
    saturate: sat,
    fillAlpha: [fill[0].alpha, fill[1].alpha] as const,
  };
}
