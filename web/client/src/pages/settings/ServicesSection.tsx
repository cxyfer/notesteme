// 服務與金鑰（pages.md §12、SEC-R4、SEC-R6、SEC-R11、Issue #50）：
// API key 儲存後只顯示末四碼，只能更換或清除；
// provider 目錄（GET /api/settings/providers）列出內建、設定檔與資料庫的 API provider，
// 支援新增／編輯／刪除資料庫 API provider、設定啟用模型範圍與測試連線；command 與 supadata 維持唯讀。
//
// 安全：key 只存在元件局部 state，送出前立即清空；不用 useMutation（它的 variables 會留在 MutationCache），
// 也不寫進 URL、localStorage、log 或 toast。PUT services 是部分更新：每次只送正在改的那一個 provider。
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { useRef, useState, type FormEvent } from "react";
import type { TFunction } from "i18next";
import { useTranslation } from "react-i18next";

import { api, apiPath } from "../../api/client";
import { describeError } from "../../api/describeError";
import { isApiError } from "../../api/errors";
import { queryKeys } from "../../api/queryKeys";
import type { components } from "../../api/schema";
import { useAdminProviders, type AdminProviderConfig } from "../../api/useProviders";
import { Button, Dialog, ErrorCallout, TextField, useToast } from "../../components";
import { ProviderEditorDrawer } from "./ProviderEditorDrawer";
import { ProviderModelScopeDrawer } from "./ProviderModelScopeDrawer";
import { Loading, Panel, SaveError, useSettingsSection } from "../../lib/settingsShared";

type ProviderTestResult = components["schemas"]["ProviderTestResult"];

// 可以設定 API key 的服務商是後端的白名單（internal/secrets/services.go 的 allowedServiceProviders），
// 不是 provider 目錄（GET /api/providers 列的是 provider 本身，id 可以是設定檔中的任意名稱），所以這裡照抄。
export const SERVICE_PROVIDERS = [
  "groq",
  "supadata",
  "anthropic",
  "openai",
  "gemini",
  "mistral",
  "openai-compatible",
] as const;
type ProviderId = (typeof SERVICE_PROVIDERS)[number];

interface ServiceSettings {
  providers?: Record<string, { api_key_last4?: string }>;
}

const SUPADATA_MODES = ["auto", "native", "generate"] as const;

export function ServicesSection() {
  const { t } = useTranslation();
  const query = useQuery({
    queryKey: queryKeys.settings("services"),
    queryFn: () => api.get("/api/settings/services") as Promise<ServiceSettings>,
  });
  return (
    <>
      <Panel title={t("settings.services.keysTitle")} description={t("settings.services.keysHint")}>
        {query.isPending ? (
          <Loading />
        ) : query.isError ? (
          <ErrorCallout
            error={query.error}
            actions={[{ label: t("common.retry"), onClick: () => void query.refetch() }]}
          />
        ) : (
          <ul className="settings-rows">
            {SERVICE_PROVIDERS.map((id) => (
              <ProviderRow key={id} id={id} last4={query.data.providers?.[id]?.api_key_last4} />
            ))}
          </ul>
        )}
      </Panel>
      <ProvidersPanel />
      <SupadataMode />
    </>
  );
}

// provider 目錄（SEC-R11、Issue #50）：內建與設定檔可設定模型範圍，資料庫 API provider 可完整編輯／刪除；
// command 只能在設定檔中定義且維持唯讀。
function ProvidersPanel() {
  const { t } = useTranslation();
  const query = useAdminProviders();
  const providers = query.data?.providers ?? [];
  const [editorState, setEditorState] = useState<
    { mode: "create" } | { mode: "edit"; provider: AdminProviderConfig } | null
  >(null);
  const [scopeTarget, setScopeTarget] = useState<AdminProviderConfig | null>(null);

  return (
    <Panel
      title={t("settings.services.providersTitle")}
      description={t("settings.services.providersHint")}
    >
      <div className="settings-actions">
        <Button variant="outline" onClick={() => setEditorState({ mode: "create" })}>
          {t("settings.services.addProvider")}
        </Button>
      </div>
      {query.isPending ? (
        <Loading />
      ) : query.isError ? (
        <ErrorCallout
          error={query.error}
          actions={[{ label: t("common.retry"), onClick: () => void query.refetch() }]}
        />
      ) : providers.length === 0 ? (
        <p className="settings-panel__description">{t("settings.services.providersEmpty")}</p>
      ) : (
        <ul className="settings-rows">
          {providers.map((p) => (
            <ProviderCatalogRow
              key={`${p.defined_in}/${p.kind}/${p.id}`}
              provider={p}
              onEdit={() => setEditorState({ mode: "edit", provider: p })}
              onManageModels={() => setScopeTarget(p)}
            />
          ))}
        </ul>
      )}
      <p className="settings-panel__description">{t("settings.services.commandHint")}</p>
      {editorState && (
        <ProviderEditorDrawer
          provider={editorState.mode === "edit" ? editorState.provider : null}
          onClose={() => setEditorState(null)}
        />
      )}
      {scopeTarget && (
        <ProviderModelScopeDrawer provider={scopeTarget} onClose={() => setScopeTarget(null)} />
      )}
    </Panel>
  );
}

function ProviderCatalogRow({
  provider: p,
  onEdit,
  onManageModels,
}: {
  provider: AdminProviderConfig;
  onEdit: () => void;
  onManageModels: () => void;
}) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [pending, setPending] = useState(false);
  const [result, setResult] = useState<ProviderTestResult | null>(null);
  const [error, setError] = useState<unknown>();
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [deleteError, setDeleteError] = useState<unknown>();

  const isCommand = p.type === "command";
  const supportsModelScope = !isCommand && p.kind !== "transcript";
  const deprecations = p.deprecations ?? [];
  const enabledModels = p.enabled_models ?? [];

  async function runTest() {
    setPending(true);
    setResult(null);
    setError(undefined);
    try {
      setResult(
        await api.post<"/api/providers/{id}/test">(
          apiPath("/api/providers/{id}/test", { id: p.id }),
          { query: { kind: p.kind } },
        ),
      );
    } catch (err) {
      setError(err);
      if (isApiError(err) && err.code === "needs_action") {
        void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
      }
    } finally {
      setPending(false);
    }
  }

  async function runDelete() {
    setDeleting(true);
    setDeleteError(undefined);
    try {
      await api.delete<"/api/providers/{id}">(apiPath("/api/providers/{id}", { id: p.id }), {
        query: { kind: p.kind },
      });
      setConfirmDelete(false);
      void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
      void qc.invalidateQueries({ queryKey: queryKeys.providers });
      void qc.invalidateQueries({ queryKey: queryKeys.adminProviders });
      toast.show({ title: t("settings.services.deleteDialog.deleted", { id: p.id }) });
    } catch (err) {
      setDeleteError(err);
    } finally {
      setDeleting(false);
    }
  }

  const keyMeta = (() => {
    if (p.defined_in !== "database") return undefined;
    if (p.api_key_last4) return t("settings.services.keySet", { last4: p.api_key_last4 });
    if (p.has_api_key) return t("settings.services.keySetMasked");
    if (p.has_env_key) return t("settings.services.keyEnvSet");
    return t("settings.services.keyNotSet");
  })();

  const scopeMeta = (() => {
    if (!supportsModelScope) return undefined;
    if (p.model_scoping && enabledModels.length > 0) {
      const previewList = enabledModels.slice(0, 3).map((m) => m.id);
      const suffix = enabledModels.length > 3 ? "…" : "";
      return t("settings.services.modelsScopedPreview", {
        count: enabledModels.length,
        models: `${previewList.join(t("common.listSeparator"))}${suffix}`,
      });
    }
    return t("settings.services.modelsUnrestricted");
  })();

  const deleteErrorMessage = (() => {
    if (deleteError === undefined) return undefined;
    if (isApiError(deleteError) && deleteError.code === "in_use") {
      const usedBy = deleteError.body.used_by ?? [];
      if (usedBy.length > 0) {
        return t("settings.services.deleteDialog.inUse", {
          users: usedBy.join(t("common.listSeparator")),
        });
      }
    }
    return undefined;
  })();

  const errorMessage = error === undefined ? undefined : testErrorMessage(t, error);
  return (
    <li className="settings-row">
      <div className="settings-row__main">
        <span className="settings-row__name">{p.id}</span>
        <span className="settings-row__meta">
          {t("settings.services.meta", {
            kind: t(`settings.services.kind.${p.kind}`),
            type: p.type,
            source: t(`settings.services.definedIn.${p.defined_in}`),
          })}
        </span>
        {p.base_url && (
          <span className="settings-row__meta">
            {t("settings.services.baseUrlMeta", { url: p.base_url })}
          </span>
        )}
        {keyMeta && <span className="settings-row__meta">{keyMeta}</span>}
        {scopeMeta && <span className="settings-row__meta">{scopeMeta}</span>}
        {isCommand && (
          <span className="settings-row__meta">{t("settings.services.commandReadOnly")}</span>
        )}
        {deprecations.map((d) => (
          <span key={d.model} className="settings-note" data-kind="warn">
            {t("settings.services.deprecation", { model: d.model, after: d.after })}
            {d.replacement &&
              ` ${t("settings.services.deprecationReplacement", { replacement: d.replacement })}`}
            {d.message && ` ${d.message}`}
          </span>
        ))}
        {!p.testable && (
          <span className="settings-row__meta">{t("settings.services.untestable")}</span>
        )}
        {result && (
          <span className="settings-note" data-kind="ok" role="status">
            {isCommand
              ? t("settings.services.testOkCommand")
              : t("settings.services.testOk", { ms: result.latency_ms })}
          </span>
        )}
        {error !== undefined && <ErrorCallout error={error} message={errorMessage} />}
      </div>
      <div className="settings-row__actions">
        <Button
          onClick={() => void runTest()}
          disabled={pending || !p.testable}
          aria-label={t("settings.services.testLabel", { name: p.id })}
        >
          {pending ? t("settings.services.testing") : t("settings.services.test")}
        </Button>
        {!p.editable && supportsModelScope && (
          <Button
            variant="outline"
            onClick={onManageModels}
            aria-label={t("settings.services.manageModelsLabel", { name: p.id })}
          >
            {t("settings.services.manageModels")}
          </Button>
        )}
        {p.editable && (
          <>
            <Button
              variant="outline"
              onClick={onEdit}
              aria-label={t("settings.services.editProviderLabel", { name: p.id })}
            >
              {t("settings.services.editProvider")}
            </Button>
            <Button
              variant="danger"
              onClick={() => {
                setDeleteError(undefined);
                setConfirmDelete(true);
              }}
              aria-label={t("settings.services.deleteProviderLabel", { name: p.id })}
            >
              {t("settings.services.deleteProvider")}
            </Button>
          </>
        )}
      </div>
      <Dialog
        open={confirmDelete}
        onOpenChange={(open) => {
          setConfirmDelete(open);
          if (!open) setDeleteError(undefined);
        }}
        title={t("settings.services.deleteDialog.title", { id: p.id })}
        description={t("settings.services.deleteDialog.body")}
        closable={false}
        footer={
          <>
            <Button variant="text" onClick={() => setConfirmDelete(false)} disabled={deleting}>
              {t("settings.common.cancel")}
            </Button>
            <Button variant="danger" onClick={() => void runDelete()} disabled={deleting}>
              {t("settings.services.deleteProvider")}
            </Button>
          </>
        }
      >
        {deleteError !== undefined && (
          <ErrorCallout error={deleteError} message={deleteErrorMessage} />
        )}
      </Dialog>
    </li>
  );
}

function ProviderRow({ id, last4 }: { id: ProviderId; last4?: string | undefined }) {
  const { t } = useTranslation();
  const qc = useQueryClient();
  const toast = useToast();
  const [editing, setEditing] = useState(false);
  // 安全：使用非受控 ref 讀取 password input，避免 React 將明文 API key 寫入 DOM value/defaultValue 屬性
  const keyInputRef = useRef<HTMLInputElement>(null);
  const [hasKeyInput, setHasKeyInput] = useState(false);
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<unknown>();
  const [confirmClear, setConfirmClear] = useState(false);
  const name = t(`settings.services.provider.${id}`);

  function clearKeyInput() {
    if (keyInputRef.current) keyInputRef.current.value = "";
    setHasKeyInput(false);
  }

  async function put(apiKey: string) {
    setPending(true);
    setError(undefined);
    try {
      const out = (await api.put<"/api/settings/{section}">("/api/settings/services", {
        body: { providers: { [id]: { api_key: apiKey } } },
      })) as ServiceSettings;
      qc.setQueryData(queryKeys.settings("services"), out);
      void qc.resetQueries({ queryKey: queryKeys.providerModelsAll });
      void qc.invalidateQueries({ queryKey: queryKeys.providers });
      void qc.invalidateQueries({ queryKey: queryKeys.adminProviders });
      return true;
    } catch (err) {
      setError(err);
      return false;
    } finally {
      setPending(false);
    }
  }

  async function onSave(e: FormEvent) {
    e.preventDefault();
    const value = (keyInputRef.current?.value ?? "").trim();
    if (!value || pending) return;
    // 送出前就清空輸入框：失敗時要重新貼上，但 key 不會留在畫面上
    clearKeyInput();
    if (await put(value)) {
      setEditing(false);
      toast.show({ title: t("settings.services.saved", { name }) });
    }
  }

  async function onClear() {
    setConfirmClear(false);
    if (await put("")) toast.show({ title: t("settings.services.cleared", { name }) });
  }

  return (
    <li className="settings-row">
      <div className="settings-row__main">
        <span className="settings-row__name">{name}</span>
        <span className="settings-row__meta">
          {last4 ? t("settings.services.keySet", { last4 }) : t("settings.services.keyNotSet")}
        </span>
      </div>
      {!editing && (
        <div className="settings-row__actions">
          <Button onClick={() => setEditing(true)}>
            {last4 ? t("settings.services.replace") : t("settings.services.set")}
          </Button>
          {last4 && (
            <Button variant="text" onClick={() => setConfirmClear(true)}>
              {t("settings.services.clear")}
            </Button>
          )}
        </div>
      )}
      {editing && (
        <form className="settings-inline-form" onSubmit={onSave}>
          <TextField
            ref={keyInputRef}
            label={t("settings.services.keyLabel", { name })}
            type="password"
            name={`api-key-${id}`}
            autoComplete="new-password"
            spellCheck={false}
            onChange={(e) => setHasKeyInput(e.target.value.trim() !== "")}
            hint={t("settings.services.keyFieldHint")}
          />
          <div className="settings-actions">
            <Button type="submit" variant="primary" disabled={pending || !hasKeyInput}>
              {t("settings.services.save")}
            </Button>
            <Button
              variant="text"
              onClick={() => {
                clearKeyInput();
                setEditing(false);
                setError(undefined);
              }}
            >
              {t("settings.common.cancel")}
            </Button>
          </div>
        </form>
      )}
      {error !== undefined && <SaveError error={error} />}
      <Dialog
        open={confirmClear}
        onOpenChange={setConfirmClear}
        title={t("settings.services.clearTitle", { name })}
        description={t("settings.services.clearBody")}
        closable={false}
        footer={
          <>
            <Button variant="text" onClick={() => setConfirmClear(false)}>
              {t("settings.common.cancel")}
            </Button>
            <Button variant="danger" onClick={() => void onClear()}>
              {t("settings.services.clear")}
            </Button>
          </>
        }
      />
    </li>
  );
}

function SupadataMode() {
  const { t } = useTranslation();
  const toast = useToast();
  const { query, save } = useSettingsSection("supadata");
  const [error, setError] = useState<unknown>();
  const mode = typeof query.data?.mode === "string" ? query.data.mode : "auto";
  return (
    <Panel title={t("settings.services.supadataTitle")}>
      {query.isPending ? (
        <Loading />
      ) : query.isError ? (
        <ErrorCallout error={query.error} />
      ) : (
        <label className="settings-field">
          <span className="field__label">{t("settings.services.supadataMode")}</span>
          <select
            value={mode}
            onChange={async (e) => {
              setError(undefined);
              try {
                await save({ ...query.data, mode: e.target.value });
                toast.show({ title: t("settings.common.saved") });
              } catch (err) {
                setError(err);
              }
            }}
          >
            {SUPADATA_MODES.map((m) => (
              <option key={m} value={m}>
                {t(`settings.services.supadata.${m}`)}
              </option>
            ))}
          </select>
        </label>
      )}
      {error !== undefined && <SaveError error={error} />}
    </Panel>
  );
}

// 測試連線的錯誤文字：upstream_failed 用後端的訊息（前端字典的 errors.upstream_failed 是講 yt-dlp 的，
// 這裡指的是 provider，後端的訊息有 provider 與狀態碼）；needs_action 的 actions 是後端的文字，接在訊息後面。
function testErrorMessage(t: TFunction, error: unknown): string {
  const base =
    isApiError(error) && error.code === "upstream_failed" && error.message
      ? error.message
      : describeError(t, error);
  const actions = isApiError(error) ? error.body.actions : undefined;
  return actions?.length
    ? `${base} ${t("settings.services.testActions", { actions: actions.join(t("common.listSeparator")) })}`
    : base;
}
