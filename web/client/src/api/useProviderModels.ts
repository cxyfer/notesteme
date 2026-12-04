// 依選定的 provider 取得可用模型清單（GET /api/providers/{id}/models，SEC-R11）。
// fail-soft：未選 provider、尚未設定 API key（409）或上游／網路錯誤時靜默回傳空陣列，
// 不阻斷使用者手動輸入自訂模型 ID；除 stages.note（engine !== "pipeline"）外抑制 Gemini 建議（GEM-R1）。
import { useQuery, useQueryClient } from "@tanstack/react-query";

import { api, apiPath } from "./client";
import { queryKeys } from "./queryKeys";
import type { components } from "./schema";

export type ProviderModel = components["schemas"]["ProviderModel"];
export type ProviderKind = "llm" | "asr" | "transcript";
type ProviderInfo = components["schemas"]["ProviderInfo"];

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
  const qc = useQueryClient();
  const id = provider?.trim() ?? "";
  const catalog = qc.getQueryData<{ providers?: readonly ProviderInfo[] }>(queryKeys.providers);
  const catalogEntry = catalog?.providers?.find((p) => p.id === id && p.kind === kind);
  const isGemini = id.toLowerCase() === "gemini" || catalogEntry?.type === "gemini";
  const enabled = id !== "" && (allowGemini || !isGemini);

  const query = useQuery({
    queryKey: queryKeys.providerModels(id, kind),
    queryFn: ({ signal }) =>
      api.get<"/api/providers/{id}/models">(apiPath("/api/providers/{id}/models", { id }), {
        query: { kind },
        signal,
      }),
    enabled,
    staleTime: STALE_MS,
    retry: false,
  });
  return !enabled || query.isError ? [] : (query.data?.models ?? []);
}
