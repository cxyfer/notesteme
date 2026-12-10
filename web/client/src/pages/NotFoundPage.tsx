import { NotFoundContent } from "../components";

/** 根路由的 404：沒有 AppShell，自己提供 <main>。 */
export function NotFoundPage() {
  return (
    <main className="main" id="main">
      <NotFoundContent />
    </main>
  );
}
