import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";

import { usePageTitle } from "../shell/usePageTitle";

/** 找不到的內容（放在 AppShell 的 <main> 裡，供 404 頁與各編輯頁共用）。 */
export function NotFoundContent() {
  const { t } = useTranslation();
  usePageTitle(t("pages.notFound.title"));
  return (
    <>
      <h1 className="page__title">{t("pages.notFound.title")}</h1>
      <p>{t("pages.notFound.body")}</p>
      <Link to="/library">{t("pages.notFound.back")}</Link>
    </>
  );
}
