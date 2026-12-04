// 依選定的 provider 取得可用模型清單（GET /api/providers/{id}/models，SEC-R11）。
// fail-soft：未選 provider、尚未設定 API key（409）或上游／網路錯誤時靜默回傳空陣列，
// 不阻斷使用者手動輸入自訂模型 ID。
import { useQuery } from "@tanstack/react-query";

import { api, apiPath } from "./client";
import { queryKeys } from "./queryKeys";
import type { components } from "./schema";

export type ProviderModel = components["schemas"]["ProviderModel"];
export type ProviderKind = "llm" | "asr" | "transcript";

const STALE_MS = 5 * 60_000;

export function useProviderModels(
  provider: string | undefined,
  kind: ProviderKind = "llm",
): readonly ProviderModel[] {
  const id = provider?.trim() ?? "";
  const query = useQuery({
    queryKey: queryKeys.providerModels(id, kind),
    queryFn: ({ signal }) =>
      api.get<"/api/providers/{id}/models">(apiPath("/api/providers/{id}/models", { id }), {
        query: { kind },
        signal,
      }),
    enabled: id !== "",
    staleTime: STALE_MS,
    retry: false,
  });
  return id === "" || query.isError ? [] : (query.data?.models ?? []);
}
