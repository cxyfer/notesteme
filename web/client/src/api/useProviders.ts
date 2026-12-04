// 共用 Provider 目錄與管理明細 hooks（Issue #50）：
//   - useProvidersCatalog：訂閱 GET /api/providers（read scope），供所有模型／provider 選擇器使用。
//   - useAdminProviders：訂閱 GET /api/settings/providers（admin scope）；僅在舊版 server 回傳 404/501 時
//     降級呼叫 GET /api/providers，其餘錯誤（401/403/5xx）原樣保留交由 UI 呈現。
import { useQuery } from "@tanstack/react-query";

import { api } from "./client";
import { isApiError } from "./errors";
import { queryKeys } from "./queryKeys";
import type { components } from "./schema";

export type ProviderInfo = components["schemas"]["ProviderInfo"];
export type AdminProviderConfig = components["schemas"]["AdminProviderConfig"];

const CATALOG_STALE_MS = 60_000;

export function useProvidersCatalog(enabled = true) {
  return useQuery({
    queryKey: queryKeys.providers,
    queryFn: ({ signal }) => api.get<"/api/providers">("/api/providers", { signal }),
    enabled,
    staleTime: CATALOG_STALE_MS,
    retry: false,
  });
}

export function useAdminProviders(enabled = true) {
  return useQuery({
    queryKey: queryKeys.adminProviders,
    queryFn: async ({ signal }): Promise<{ providers: AdminProviderConfig[] }> => {
      try {
        const res = await api.get<"/api/settings/providers">("/api/settings/providers", { signal });
        return { providers: res.providers ?? [] };
      } catch (err) {
        if (isApiError(err) && (err.status === 404 || err.status === 501)) {
          const fallback = await api.get<"/api/providers">("/api/providers", { signal });
          return {
            providers: (fallback.providers ?? []).map((p) => ({
              ...p,
              scope_version: 0,
            })),
          };
        }
        throw err;
      }
    },
    enabled,
    staleTime: CATALOG_STALE_MS,
    retry: false,
  });
}
