// 單部影音詳情的 React Query hook：媒體庫列、總覽頁與佇列頁共用同一份快取與輪詢策略。
import { useQuery } from "@tanstack/react-query";

import { api, apiPath } from "./client";
import { queryKeys } from "./queryKeys";

/** 有進度的執行中步驟時，重新讀取詳情的間隔（任務完成不發 SSE，LIB-R24） */
export const PROGRESS_POLL_MS = 60_000;

export function useItemDetail(id: string, opts: { pollProgress?: boolean } = {}) {
  return useQuery({
    queryKey: queryKeys.items.detail(id),
    queryFn: ({ signal }) =>
      api.get<"/api/items/{id}">(apiPath("/api/items/{id}", { id }), { signal }),
    staleTime: 30_000,
    refetchInterval: opts.pollProgress
      ? (q) =>
          q.state.data?.stages?.some((s) => s.status === "running" && s.progress)
            ? PROGRESS_POLL_MS
            : false
      : false,
  });
}
