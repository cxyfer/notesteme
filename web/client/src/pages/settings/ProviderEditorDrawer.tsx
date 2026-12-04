// 新增與編輯資料庫 API Provider 的 560px 抽屜（Issue #50）：
// 安全規則：API key 採非受控 password input（ref 讀取），絕不寫入 DOM value/defaultValue 屬性或 QueryCache/MutationCache，送出／關閉前立即清空。
// 樂觀鎖：編輯模式帶 expected_version 與 expected_scope_version，409 conflict 保留未存編輯並提供重新載入按鈕。
import { useQueryClient } from "@tanstack/react-query";
import { useId, useMemo, useRef, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";

import { api, apiPath } from "../../api/client";
import { isApiError } from "../../api/errors";
import { queryKeys } from "../../api/queryKeys";
import type { components } from "../../api/schema";
import type { AdminProviderConfig } from "../../api/useProviders";
import type { ProviderModel } from "../../api/useProviderModels";
import {
  Button,
  Drawer,
  ErrorCallout,
  ModelDatalist,
  SelectField,
  TextField,
  useToast,
} from "../../components";
import { ProviderModelsPicker } from "./ProviderModelsPicker";

type ProviderCreateBody = components["schemas"]["ProviderCreateBody"];
type ProviderUpdateBody = components["schemas"]["ProviderUpdateBody"];

const LLM_TYPES = ["openai", "anthropic", "gemini"] as const;
const ASR_TYPES = ["openai-compatible", "mistral"] as const;
const PROVIDER_KINDS = ["llm", "asr"] as const;
const BASE_URL_PLACEHOLDER = "https://api.example.com/v1";

export interface ProviderEditorDrawerProps {
  /** null 表示新增模式；傳入既有 provider 表示編輯模式 */
  provider: AdminProviderConfig | null;
  onClose: () => void;
}

export function ProviderEditorDrawer({ provider, onClose }: ProviderEditorDrawerProps) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const formId = useId();
  const defaultModelListId = useId();
  const isEdit = provider !== null;

  const [id, setId] = useState(provider?.id ?? "");
  const [kind, setKind] = useState<"llm" | "asr">(provider?.kind === "asr" ? "asr" : "llm");
  const [type, setType] = useState(
    provider?.type ?? (provider?.kind === "asr" ? ASR_TYPES[0] : LLM_TYPES[0]),
  );
  const [baseUrl, setBaseUrl] = useState(provider?.base_url ?? "");
  // 安全：使用非受控 ref 讀取 password input，避免 React 將明文 API key 寫入 DOM value/defaultValue 屬性
  const apiKeyInputRef = useRef<HTMLInputElement>(null);
  const [clearKey, setClearKey] = useState(false);

  function clearApiKeyInput() {
    if (apiKeyInputRef.current) apiKeyInputRef.current.value = "";
  }
  const [rpm, setRpm] = useState(String(provider?.rpm ?? 0));
  const [tpm, setTpm] = useState(String(provider?.tpm ?? 0));
  const [defaultModel, setDefaultModel] = useState(provider?.default_model ?? "");
  const [enabledModels, setEnabledModels] = useState<ProviderModel[]>(() => [
    ...(provider?.enabled_models ?? []),
  ]);
  const [discoveredModels, setDiscoveredModels] = useState<readonly ProviderModel[]>([]);
  const [expectedVersion, setExpectedVersion] = useState(provider?.version ?? 0);
  const [expectedScopeVersion, setExpectedScopeVersion] = useState(provider?.scope_version ?? 0);
  const [hasStoredKey, setHasStoredKey] = useState(Boolean(provider?.has_api_key));

  const [saving, setSaving] = useState(false);
  const [error, setError] = useState<unknown>();

  const typeOptions = (kind === "asr" ? ASR_TYPES : LLM_TYPES).map((v) => ({
    value: v,
    label: v,
  }));
  const kindOptions = PROVIDER_KINDS.map((k) => ({
    value: k,
    label: t(`settings.services.kind.${k}`),
  }));

  function handleKindChange(nextKind: "llm" | "asr") {
    setKind(nextKind);
    setType(nextKind === "asr" ? ASR_TYPES[0] : LLM_TYPES[0]);
  }

  async function reloadLatest() {
    if (!provider) return;
    setError(undefined);
    try {
      const fresh = await qc.fetchQuery({
        queryKey: queryKeys.adminProviders,
        queryFn: () => api.get<"/api/settings/providers">("/api/settings/providers"),
        // 衝突復原時強制略過 QueryClient 預設 30 秒 staleTime，確保取得最新 version 與設定
        staleTime: 0,
      });
      const updated = (fresh.providers ?? []).find(
        (p) => p.id === provider.id && p.kind === provider.kind,
      );
      if (!updated) {
        onClose();
        return;
      }
      setType(updated.type);
      setBaseUrl(updated.base_url ?? "");
      clearApiKeyInput();
      setClearKey(false);
      setRpm(String(updated.rpm ?? 0));
      setTpm(String(updated.tpm ?? 0));
      setDefaultModel(updated.default_model ?? "");
      setEnabledModels([...(updated.enabled_models ?? [])]);
      setExpectedVersion(updated.version ?? 0);
      setExpectedScopeVersion(updated.scope_version ?? 0);
      setHasStoredKey(Boolean(updated.has_api_key));
    } catch (err) {
      setError(err);
    }
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (saving) return;
    const submittedKey = (apiKeyInputRef.current?.value ?? "").trim();
    // 送出前先清空輸入框，確保明文金鑰不留在畫面上
    clearApiKeyInput();
    setSaving(true);
    setError(undefined);

    const parsedRpm = Math.max(0, Number.parseInt(rpm || "0", 10) || 0);
    const parsedTpm = Math.max(0, Number.parseInt(tpm || "0", 10) || 0);

    try {
      if (isEdit) {
        const body: ProviderUpdateBody = {
          type,
          base_url: baseUrl.trim(),
          enabled_models: enabledModels,
          expected_version: expectedVersion,
          expected_scope_version: expectedScopeVersion,
        };
        if (kind === "llm") {
          body.rpm = parsedRpm;
          body.tpm = parsedTpm;
        } else {
          body.default_model = defaultModel.trim();
        }
        if (clearKey) {
          body.api_key = "";
        } else if (submittedKey !== "") {
          body.api_key = submittedKey;
        }
        await api.patch<"/api/providers/{id}">(
          apiPath("/api/providers/{id}", { id: provider.id }),
          {
            query: { kind: provider.kind },
            body,
          },
        );
        void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
        void qc.invalidateQueries({ queryKey: queryKeys.providers });
        void qc.invalidateQueries({ queryKey: queryKeys.adminProviders });
        toast.show({
          title: t("settings.services.providerDialog.updated", { id: provider.id }),
        });
        onClose();
      } else {
        const trimmedId = id.trim();
        const body: ProviderCreateBody = {
          id: trimmedId,
          kind,
          type,
          base_url: baseUrl.trim(),
          enabled_models: enabledModels,
        };
        if (submittedKey !== "") {
          body.api_key = submittedKey;
        }
        if (kind === "llm") {
          body.rpm = parsedRpm;
          body.tpm = parsedTpm;
        } else {
          body.default_model = defaultModel.trim();
        }
        await api.post<"/api/providers">("/api/providers", { body });
        void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
        void qc.invalidateQueries({ queryKey: queryKeys.providers });
        void qc.invalidateQueries({ queryKey: queryKeys.adminProviders });
        toast.show({
          title: t("settings.services.providerDialog.created", { id: trimmedId }),
        });
        onClose();
      }
    } catch (err) {
      setError(err);
    } finally {
      setSaving(false);
    }
  }

  const isConflict = isApiError(error) && error.code === "conflict";
  const discoverParamsKey = `${isEdit ? provider.id : "new"}|${kind}|${type}|${baseUrl.trim()}`;
  const defaultModelSuggestions = useMemo(() => {
    const out: ProviderModel[] = [];
    const seen = new Set<string>();
    for (const m of enabledModels) {
      if (!seen.has(m.id)) {
        seen.add(m.id);
        out.push(m);
      }
    }
    for (const m of discoveredModels) {
      if (!seen.has(m.id)) {
        seen.add(m.id);
        out.push(m);
      }
    }
    return out;
  }, [enabledModels, discoveredModels]);

  return (
    <Drawer
      open
      onOpenChange={(open) => {
        if (!open) {
          clearApiKeyInput();
          onClose();
        }
      }}
      title={
        isEdit
          ? t("settings.services.providerDialog.editTitle", { id: provider.id })
          : t("settings.services.providerDialog.addTitle")
      }
      description={t("settings.services.providerDialog.description")}
      footer={
        <Button
          type="submit"
          form={formId}
          variant="primary"
          disabled={saving || (!isEdit && id.trim() === "")}
        >
          {saving ? t("common.saving") : t("common.saveChanges")}
        </Button>
      }
    >
      <form id={formId} className="settings-form" onSubmit={handleSubmit} noValidate>
        <TextField
          label={t("settings.services.providerDialog.id")}
          value={id}
          onChange={(e) => setId(e.target.value)}
          hint={t("settings.services.providerDialog.idHint")}
          disabled={isEdit || saving}
          required
          autoComplete="off"
        />

        <SelectField
          label={t("settings.services.providerDialog.kind")}
          value={kind}
          onChange={(e) => handleKindChange(e.target.value === "asr" ? "asr" : "llm")}
          options={kindOptions}
          disabled={isEdit || saving}
        />

        <SelectField
          label={t("settings.services.providerDialog.type")}
          value={type}
          onChange={(e) => setType(e.target.value)}
          options={typeOptions}
          disabled={saving}
        />

        <TextField
          label={t("settings.services.providerDialog.baseUrl")}
          value={baseUrl}
          onChange={(e) => setBaseUrl(e.target.value)}
          hint={t("settings.services.providerDialog.baseUrlHint")}
          disabled={saving}
          autoComplete="off"
          placeholder={BASE_URL_PLACEHOLDER}
        />

        <TextField
          ref={apiKeyInputRef}
          label={t("settings.services.providerDialog.apiKey")}
          type="password"
          name="provider-api-key"
          autoComplete="new-password"
          spellCheck={false}
          onChange={(e) => {
            if (e.target.value !== "") setClearKey(false);
          }}
          hint={
            isEdit
              ? t("settings.services.providerDialog.apiKeyEditHint")
              : t("settings.services.keyFieldHint")
          }
          disabled={saving || clearKey}
        />

        {isEdit && hasStoredKey && (
          <label className="settings-check">
            <input
              type="checkbox"
              checked={clearKey}
              disabled={saving}
              onChange={(e) => {
                setClearKey(e.target.checked);
                if (e.target.checked) clearApiKeyInput();
              }}
            />
            <span>{t("settings.services.providerDialog.clearKey")}</span>
          </label>
        )}

        {kind === "llm" ? (
          <div className="settings-inline-form">
            <TextField
              label={t("settings.services.providerDialog.rpm")}
              type="number"
              min={0}
              value={rpm}
              onChange={(e) => setRpm(e.target.value)}
              hint={t("settings.services.providerDialog.limitHint")}
              disabled={saving}
            />
            <TextField
              label={t("settings.services.providerDialog.tpm")}
              type="number"
              min={0}
              value={tpm}
              onChange={(e) => setTpm(e.target.value)}
              hint={t("settings.services.providerDialog.limitHint")}
              disabled={saving}
            />
          </div>
        ) : (
          <>
            <TextField
              label={t("settings.services.providerDialog.defaultModel")}
              value={defaultModel}
              list={defaultModelListId}
              onChange={(e) => setDefaultModel(e.target.value)}
              disabled={saving}
              autoComplete="off"
            />
            <ModelDatalist id={defaultModelListId} models={defaultModelSuggestions} />
          </>
        )}

        <ProviderModelsPicker
          getDiscoverRequest={() => {
            const currentKey = (apiKeyInputRef.current?.value ?? "").trim();
            return {
              ...(isEdit ? { provider_id: provider.id } : {}),
              kind,
              type,
              base_url: baseUrl.trim(),
              ...(currentKey !== "" ? { api_key: currentKey } : {}),
            };
          }}
          paramsKey={discoverParamsKey}
          selected={enabledModels}
          onChange={setEnabledModels}
          onDiscovered={setDiscoveredModels}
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
