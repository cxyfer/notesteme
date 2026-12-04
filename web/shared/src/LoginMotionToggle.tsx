// 登入頁滿版背景動態的暫停／恢復切換鈕（WCAG 2.2.2 Pause, Stop, Hide；Web Interface Guidelines）。
// Client 與 Hub 共用，所以不依賴個別 app 的圖示套件，用簡潔內聯 SVG 呈現。
// 名稱固定、狀態以 aria-pressed 表示，與顯示密碼切換鈕一致；prefers-reduced-motion 時由 CSS 隱藏。
interface LoginMotionToggleProps {
  paused: boolean;
  label: string;
  onToggle: () => void;
}

export function LoginMotionToggle({
  paused,
  label,
  onToggle,
}: LoginMotionToggleProps) {
  return (
    <button
      type="button"
      className="login__motion"
      aria-label={label}
      aria-pressed={paused}
      title={label}
      onClick={onToggle}
    >
      <svg
        width={16}
        height={16}
        viewBox="0 0 16 16"
        fill="currentColor"
        aria-hidden="true"
        focusable="false"
      >
        {paused ? (
          <path d="M5 3.35a.6.6 0 0 1 .92-.51l7.1 4.65a.6.6 0 0 1 0 1.02l-7.1 4.65A.6.6 0 0 1 5 12.65V3.35Z" />
        ) : (
          <>
            <rect x={4} y={3} width={2.5} height={10} rx={0.9} />
            <rect x={9.5} y={3} width={2.5} height={10} rx={0.9} />
          </>
        )}
      </svg>
    </button>
  );
}
