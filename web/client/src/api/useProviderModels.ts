// 依選定的 provider 取得可用模型清單（GET /api/providers/{id}/models，SEC-R11、Issue #50）。
// fail-soft：未選 provider、尚未設定 API key（409）或上游／網路錯誤時靜默回傳空陣列，
// 不阻斷使用者手動輸入自訂模型 ID；除 stages.note（生效 engine 為 gemini）外抑制 Gemini 建議（GEM-R1）。
import { useQuery } from "@tanstack/react-query";

import { api, apiPath } from "./client";
import { queryKeys } from "./queryKeys";
import type { components } from "./schema";
import { useProvidersCatalog } from "./useProviders";

export type ProviderModel = components["schemas"]["ProviderModel"];
export type ProviderKind = "llm" | "asr" | "transcript";

export interface UseProviderModelsOptions {
  kind?: ProviderKind;
  allowGemini?: boolean;
}

export interface ProviderModelOptionsResult {
  models: readonly ProviderModel[];
  scoped: boolean;
  isLoading: boolean;
  hasCatalogEntry: boolean;
  error: unknown;
}

const STALE_MS = 5 * 60_000;

export function useProviderModelOptions(
  provider: string | undefined,
  options: ProviderKind | UseProviderModelsOptions = {},
): ProviderModelOptionsResult {
  const { kind = "llm", allowGemini = false } =
    typeof options === "string" ? { kind: options } : options;
  const id = provider?.trim() ?? "";

  // 訂閱 provider 目錄以取得實際 provider type 與是否屬於已知目錄項目。
  const catalogQuery = useProvidersCatalog(id !== "");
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

  if (!id) {
    return { models: [], scoped: false, isLoading: false, hasCatalogEntry: false, error: null };
  }
  if (!enabled) {
    return {
      models: [],
      scoped: false,
      isLoading: waitingCatalog,
      hasCatalogEntry: Boolean(catalogEntry),
      error: null,
    };
  }
  if (query.isError) {
    return {
      models: [],
      scoped: Boolean(catalogEntry?.model_scoping),
      isLoading: false,
      hasCatalogEntry: Boolean(catalogEntry),
      error: query.error,
    };
  }
  if (!allowGemini && query.data?.provider_type === "gemini") {
    return {
      models: [],
      scoped: false,
      isLoading: false,
      hasCatalogEntry: Boolean(catalogEntry),
      error: null,
    };
  }
  return {
    models: query.data?.models ?? [],
    scoped: Boolean(query.data?.scoped ?? catalogEntry?.model_scoping),
    isLoading: query.isPending,
    hasCatalogEntry: Boolean(catalogEntry),
    error: null,
  };
}

export function useProviderModels(
  provider: string | undefined,
  options: ProviderKind | UseProviderModelsOptions = {},
): readonly ProviderModel[] {
  return useProviderModelOptions(provider, options).models;
}
