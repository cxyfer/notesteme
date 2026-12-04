// 依選定的 provider 取得可用模型清單（GET /api/providers/{id}/models，SEC-R11）。
// fail-soft：未選 provider、尚未設定 API key（409）或上游／網路錯誤時靜默回傳空陣列，
// 不阻斷使用者手動輸入自訂模型 ID；除 stages.note（生效 engine 為 gemini）外抑制 Gemini 建議（GEM-R1）。
import { useQuery } from "@tanstack/react-query";

import { api, apiPath } from "./client";
import { queryKeys } from "./queryKeys";
import type { components } from "./schema";

export type ProviderModel = components["schemas"]["ProviderModel"];
export type ProviderKind = "llm" | "asr" | "transcript";

export interface UseProviderModelsOptions {
  kind?: ProviderKind;
  allowGemini?: boolean;
}

const STALE_MS = 5 * 60_000;

export function useProviderModels(
  provider: string | undefined,
  options: ProviderKind | UseProviderModelsOptions = {},
): readonly ProviderModel[] {
  const { kind = "llm", allowGemini = false } =
    typeof options === "string" ? { kind: options } : options;
  const id = provider?.trim() ?? "";

  // 訂閱 provider 目錄以取得實際的 provider type（避免未先造訪設定頁時漏判自訂或覆寫的 gemini provider）。
  const catalogQuery = useQuery({
    queryKey: queryKeys.providers,
    queryFn: ({ signal }) => api.get<"/api/providers">("/api/providers", { signal }),
    enabled: id !== "" && !allowGemini,
    staleTime: STALE_MS,
    retry: false,
  });

  const catalogEntry = catalogQuery.data?.providers?.find((p) => p.id === id && p.kind === kind);
  const catalogKnown = catalogQuery.data?.providers !== undefined;
  const waitingCatalog = id !== "" && !allowGemini && !catalogKnown && catalogQuery.isPending;
  const isGemini = catalogEntry
    ? catalogEntry.type === "gemini"
    : !catalogKnown && id.toLowerCase() === "gemini";
  const enabled = id !== "" && !waitingCatalog && (allowGemini || !isGemini);

  const query = useQuery({
    queryKey: queryKeys.providerModels(id, kind),
    queryFn: ({ signal }) =>
      api.get<"/api/providers/{id}/models">(apiPath("/api/providers/{id}/models", { id }), {
        query: { kind },
        signal,
      }),
    enabled,
    staleTime: STALE_MS,
    refetchOnWindowFocus: true,
    retry: false,
  });
  if (!enabled || query.isError) return [];
  if (!allowGemini && query.data?.provider_type === "gemini") return [];
  return query.data?.models ?? [];
}
