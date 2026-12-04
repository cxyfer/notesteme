// 登入（docs/ui/pages.md §13）：單一密碼；密碼錯誤時欄位下方顯示「密碼不正確。」，
// 連續失敗被鎖定（429 login_locked）時按鈕停用並顯示倒數；登入後導回原本的路徑。
// 登入頁網址的 next（伺服器的頁面路由帶來，ENTRY-R5）與 redirect（UI 自己帶的）都交給後端檢查，
// 只前往登入回應中的 next（ENTRY-R6），不直接使用網址中的值。
// OIDC 啟用時多一個「用 <issuer 的主機名稱> 登入」（AUTH 的 UI 說明）：連到 /api/auth/oidc/start?next=，
// next 同樣由後端以 SafeNext 檢查（AUTH-R17）。登入方式取自免驗證的 GET /api/auth/methods，失敗時不顯示按鈕。
// 外觀是 Liquid Glass（owner 2026-12-01）：玻璃卡片壓在產品自己的時間帶上（web/shared 的 LoginBackdrop、
// login-glass.css）。背景是固定的示意資料、純裝飾，不呼叫任何 API。
// 密碼欄只在有滑鼠或觸控板時自動聚焦：觸控裝置一進頁面就彈出螢幕鍵盤，會把卡片與背景推開。
import { Eye } from "@phosphor-icons/react/dist/csr/Eye";
import { EyeSlash } from "@phosphor-icons/react/dist/csr/EyeSlash";
import { followGlassGlow, resetGlassGlow } from "@shared/loginGlow";
import { LoginMotionToggle } from "@shared/LoginMotionToggle";
import { getRouteApi, useNavigate } from "@tanstack/react-router";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import {
  lazy,
  Suspense,
  useEffect,
  useId,
  useRef,
  useState,
  type ComponentType,
  type FormEvent,
} from "react";
import { useTranslation } from "react-i18next";

import { api } from "../api/client";
import { describeError } from "../api/describeError";
import { isApiError } from "../api/errors";
import { authMethodsQuery } from "../auth/insecure";
import { safeRedirect } from "../auth/session";
import { Button, Icon } from "../components";
import { canAutoFocus } from "../shell/media";
import { usePageTitle } from "../shell/usePageTitle";

const route = getRouteApi("/login");

// 背景時間帶是裝飾，lazy 載入，不進初始 bundle（以檔案路徑匯入，不經過 @shared 的 index）。
// chunk 讀取失敗時不畫背景：登入頁照常顯示，不換成路由的錯誤畫面。
const LoginBackdrop = lazy<ComponentType>(() =>
  import("@shared/LoginBackdrop").then(
    (m) => ({ default: m.LoginBackdrop }),
    () => ({ default: () => null }),
  ),
);

// 只有密碼、沒有帳號：給密碼管理器一個固定的帳號名稱（不是顯示的文字）
const PASSWORD_MANAGER_USERNAME = "notesteme";
// 字標是產品名稱，不給瀏覽器翻譯
const NO_TRANSLATE = "no";

export function LoginPage() {
  const { t } = useTranslation();
  usePageTitle(t("login.title"));
  const { redirect, next } = route.useSearch();
  const navigate = useNavigate();
  const qc = useQueryClient();
  const id = useId();
  const passwordRef = useRef<HTMLInputElement>(null);
  const [password, setPassword] = useState("");
  const [reveal, setReveal] = useState(false);
  const [motionPaused, setMotionPaused] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();
  // 每次失敗加一：同樣的訊息再出現一次時重新掛載 role="alert"，螢幕閱讀器才會再讀一次
  const [attempt, setAttempt] = useState(0);
  const [lockedUntil, setLockedUntil] = useState<number>();
  const [now, setNow] = useState(() => Date.now());
  // 只在第一次渲染判斷（之後接上滑鼠也不改變）
  const [focusPassword] = useState(canAutoFocus);
  const methods = useQuery(authMethodsQuery);
  const oidc = methods.data?.oidc;
  const requested = next ?? redirect;
  const oidcHref =
    "/api/auth/oidc/start" + (requested ? `?next=${encodeURIComponent(requested)}` : "");

  // 無驗證模式（AUTH-R3）不需要登入：直接回到要去的頁面（例如登出之後）。
  const insecure = methods.data?.insecure_no_auth === true;
  useEffect(() => {
    if (insecure) void navigate({ href: safeRedirect(requested), replace: true });
  }, [insecure, navigate, requested]);

  const remaining = lockedUntil ? Math.max(0, Math.ceil((lockedUntil - now) / 1000)) : 0;
  useEffect(() => {
    if (!lockedUntil) return;
    const timer = setInterval(() => {
      const n = Date.now();
      setNow(n);
      if (n >= lockedUntil) {
        setLockedUntil(undefined);
        setError(undefined);
      }
    }, 1000);
    return () => clearInterval(timer);
  }, [lockedUntil]);

  async function onSubmit(e: FormEvent) {
    e.preventDefault();
    if (pending || remaining > 0) return;
    if (password === "") {
      passwordRef.current?.focus();
      return;
    }
    setPending(true);
    setError(undefined);
    try {
      const res = await api.post("/api/auth/login", {
        body: requested ? { password, next: requested } : { password },
      });
      qc.clear();
      // 後端已檢查過；這裡再過一次 safeRedirect（例如 "/" 與 /login 換成媒體庫）。用 href：next 可能帶 query。
      await navigate({ href: safeRedirect(res.next), replace: true });
    } catch (err) {
      setError(err);
      setAttempt((a) => a + 1);
      if (isApiError(err) && err.code === "invalid_password") {
        passwordRef.current?.focus();
      } else if (isApiError(err) && err.code === "login_locked") {
        const secs = err.body.retry_after_s ?? 60;
        const n = Date.now();
        setNow(n);
        setLockedUntil(n + secs * 1000);
      }
    } finally {
      setPending(false);
    }
  }

  // 只顯示後端會回的兩種：密碼錯誤、鎖定（retry_after_s）；其他錯誤（網路、5xx）用一般的錯誤說明。
  // 鎖定的訊息帶鎖定當下的秒數（之後不跟著倒數改變）：role="alert" 只讀一次，鍵盤與螢幕閱讀器使用者也知道要等多久；
  // 倒數只在停用的按鈕上每秒更新（不朗讀）。error 在鎖定期間不變，所以秒數是固定的。
  const invalid = isApiError(error) && error.code === "invalid_password";
  const locked = isApiError(error) && error.code === "login_locked";
  let message: string | undefined;
  if (invalid) message = t("login.invalidPassword");
  else if (locked) message = t("login.lockedNotice", { count: error.body.retry_after_s ?? 60 });
  else if (error !== undefined) message = describeError(t, error);
  const messageId = `${id}-message`;
  const passwordId = `${id}-password`;

  return (
    <main className="login" id="main" data-motion={motionPaused ? "paused" : undefined}>
      <Suspense fallback={null}>
        <LoginBackdrop />
      </Suspense>
      <section
        className="login__card"
        aria-labelledby={`${id}-mark`}
        onPointerMove={followGlassGlow}
        onPointerLeave={resetGlassGlow}
      >
        <h1 className="login__mark" id={`${id}-mark`} translate={NO_TRANSLATE}>
          {t("app.name")}
        </h1>
        <form className="login__form" onSubmit={onSubmit} noValidate>
          {/* 只有密碼、沒有帳號：給密碼管理器一個固定的帳號名稱，才能存下與自動填入 */}
          <input
            type="text"
            name="username"
            autoComplete="username"
            value={PASSWORD_MANAGER_USERNAME}
            readOnly
            hidden
          />
          <label className="login__label" htmlFor={passwordId}>
            {t("login.password")}
          </label>
          <div className="login__well" data-invalid={invalid ? "" : undefined}>
            <input
              ref={passwordRef}
              id={passwordId}
              className="login__input"
              type={reveal ? "text" : "password"}
              name="password"
              autoComplete="current-password"
              autoFocus={focusPassword}
              required
              spellCheck={false}
              autoCapitalize="off"
              value={password}
              aria-invalid={invalid ? true : undefined}
              aria-describedby={messageId}
              onChange={(e) => setPassword(e.target.value)}
            />
            {/* 名稱固定、狀態用 aria-pressed（不同時換名稱） */}
            <button
              type="button"
              className="login__reveal"
              aria-label={t("login.showPassword")}
              aria-pressed={reveal}
              onClick={() => setReveal((r) => !r)}
            >
              <Icon icon={reveal ? EyeSlash : Eye} />
            </button>
          </div>
          {/* 事先保留兩行高度；320px 時較長的訊息折成三行，卡片會長高（pages.md §13） */}
          <div className="login__message" id={messageId}>
            {message && (
              <p key={attempt} role="alert" data-kind={locked ? "wait" : undefined}>
                {message}
              </p>
            )}
          </div>
          <Button type="submit" variant="primary" disabled={pending || remaining > 0}>
            {remaining > 0
              ? t("login.retryIn", { seconds: remaining })
              : pending
                ? t("login.submitting")
                : t("login.submit")}
          </Button>
        </form>
        {oidc?.enabled && oidc.host && (
          <>
            <p className="login__or">{t("login.or")}</p>
            <a className="button button--outline" href={oidcHref}>
              {t("login.oidc", { host: oidc.host })}
            </a>
          </>
        )}
      </section>
      <LoginMotionToggle
        paused={motionPaused}
        label={t("login.pauseBackdrop")}
        onToggle={() => setMotionPaused((p) => !p)}
      />
    </main>
  );
}
