// 設定內建／設定檔 Provider 啟用模型範圍的 560px 抽屜（Issue #50）：
// 呼叫 PUT /api/providers/{id}/models?kind=...，附帶 expected_scope_version 樂觀鎖。
import { useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";

import { api, apiPath } from "../../api/client";
import { isApiError } from "../../api/errors";
import { queryKeys } from "../../api/queryKeys";
import type { AdminProviderConfig } from "../../api/useProviders";
import type { ProviderModel } from "../../api/useProviderModels";
import { Button, Drawer, ErrorCallout, useToast } from "../../components";
import { ProviderModelsPicker } from "./ProviderModelsPicker";

export interface ProviderModelScopeDrawerProps {
  provider: AdminProviderConfig;
  onClose: () => void;
}

export function ProviderModelScopeDrawer({ provider, onClose }: ProviderModelScopeDrawerProps) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const formId = useId();

  const [selected, setSelected] = useState<ProviderModel[]>(() => [
    ...(provider.enabled_models ?? []),
  ]);
  const [expectedScopeVersion, setExpectedScopeVersion] = useState(provider.scope_version ?? 0);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();

  async function reloadLatest() {
    setError(undefined);
    try {
      const fresh = await qc.fetchQuery({
        queryKey: queryKeys.adminProviders,
        queryFn: () => api.get<"/api/settings/providers">("/api/settings/providers"),
        // 衝突復原時強制略過 QueryClient 預設 30 秒 staleTime，確保取得最新 scope_version 與啟用模型
        staleTime: 0,
      });
      const updated = (fresh.providers ?? []).find(
        (p) => p.id === provider.id && p.kind === provider.kind,
      );
      if (!updated) {
        onClose();
        return;
      }
      setSelected([...(updated.enabled_models ?? [])]);
      setExpectedScopeVersion(updated.scope_version ?? 0);
    } catch (err) {
      setError(err);
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (saving) return;
    setSaving(true);
    setError(undefined);
    try {
      await api.put<"/api/providers/{id}/models">(
        apiPath("/api/providers/{id}/models", { id: provider.id }),
        {
          query: { kind: provider.kind },
          body: {
            enabled_models: selected,
            expected_scope_version: expectedScopeVersion,
          },
        },
      );
      void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
      void qc.invalidateQueries({ queryKey: queryKeys.providers });
      void qc.invalidateQueries({ queryKey: queryKeys.adminProviders });
      toast.show({
        title: t("settings.services.modelsDialog.saved", { id: provider.id }),
      });
      onClose();
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  }

  const isConflict = isApiError(error) && error.code === "conflict";
  const discoverKind = provider.kind === "asr" ? "asr" : "llm";

  return (
    <Drawer
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t("settings.services.modelsDialog.title", { id: provider.id })}
      description={t("settings.services.modelsDialog.description")}
      footer={
        <Button type="submit" form={formId} variant="primary" disabled={saving}>
          {saving ? t("common.saving") : t("common.saveChanges")}
        </Button>
      }
    >
      <form id={formId} className="settings-form" onSubmit={handleSubmit} noValidate>
        <ProviderModelsPicker
          getDiscoverRequest={() => ({
            provider_id: provider.id,
            kind: discoverKind,
          })}
          paramsKey={`${provider.id}|${provider.kind}`}
          selected={selected}
          onChange={setSelected}
          disabled={saving}
        />

        {error !== undefined && (
          <ErrorCallout
            error={error}
            actions={
              isConflict
                ? [
                    {
                      label: t("settings.services.providerDialog.reloadLatest"),
                      onClick: () => void reloadLatest(),
                    },
                  ]
                : undefined
            }
          />
        )}
      </form>
    </Drawer>
  );
}
