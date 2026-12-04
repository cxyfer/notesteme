// Provider 可用模型探索與範圍勾選器（Issue #50）：
// 統一呼叫 POST /api/providers/discover-models（回傳 latency_ms），維護 AbortController + 遞增序號
// 避免參數變更或關閉抽屜後舊回應覆寫新狀態；支援搜尋篩選、批次勾選、手動補增與客製模型置頂。
import { useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";

import { api } from "../../api/client";
import type { components } from "../../api/schema";
import type { ProviderModel } from "../../api/useProviderModels";
import { Button, ErrorCallout, TextField } from "../../components";

type ProviderDiscoverBody = components["schemas"]["ProviderDiscoverBody"];

export interface ProviderModelsPickerProps {
  /** 回傳最新的探索請求參數（由呼叫端從 local state 組裝，不放進任何快取） */
  getDiscoverRequest: () => ProviderDiscoverBody;
  /** 非密鑰參數指紋：變更時自動取消進行中請求並清空舊遠端清單 */
  paramsKey: string;
  selected: readonly ProviderModel[];
  onChange: (next: ProviderModel[]) => void;
  onDiscovered?: (models: readonly ProviderModel[]) => void;
  disabled?: boolean;
}

export function ProviderModelsPicker({
  getDiscoverRequest,
  paramsKey,
  selected,
  onChange,
  onDiscovered,
  disabled,
}: ProviderModelsPickerProps) {
  const { t } = useTranslation();
  const [remoteModels, setRemoteModels] = useState<ProviderModel[]>([]);
  const [latencyMs, setLatencyMs] = useState<number | null>(null);
  const [fetching, setFetching] = useState(false);
  const [fetchError, setFetchError] = useState<unknown>();
  const [search, setSearch] = useState("");
  const [manualInput, setManualInput] = useState("");

  const abortRef = useRef<AbortController | null>(null);
  const fetchSeqRef = useRef(0);
  const prevParamsKeyRef = useRef(paramsKey);
  const onDiscoveredRef = useRef(onDiscovered);
  useEffect(() => {
    onDiscoveredRef.current = onDiscovered;
  }, [onDiscovered]);

  // 參數變更時中止過期探索請求並清除舊遠端結果（同時通知外層清空過期候選）
  useEffect(() => {
    if (prevParamsKeyRef.current !== paramsKey) {
      prevParamsKeyRef.current = paramsKey;
      abortRef.current?.abort();
      abortRef.current = null;
      fetchSeqRef.current += 1;
      setFetching(false);
      setRemoteModels([]);
      setLatencyMs(null);
      setFetchError(undefined);
      onDiscoveredRef.current?.([]);
    }
  }, [paramsKey]);

  // 元件卸載（例如關閉抽屜）時中止進行中的探索請求
  useEffect(() => {
    return () => {
      abortRef.current?.abort();
      abortRef.current = null;
      fetchSeqRef.current += 1;
    };
  }, []);

  async function runDiscover() {
    abortRef.current?.abort();
    const ctrl = new AbortController();
    abortRef.current = ctrl;
    const seq = ++fetchSeqRef.current;

    setFetching(true);
    setFetchError(undefined);
    try {
      const body = getDiscoverRequest();
      const res = await api.post<"/api/providers/discover-models">(
        "/api/providers/discover-models",
        { body, signal: ctrl.signal },
      );
      if (seq !== fetchSeqRef.current) return;
      const list = res.models ?? [];
      setRemoteModels(list);
      setLatencyMs(res.latency_ms);
      onDiscovered?.(list);
    } catch (err) {
      if (err instanceof DOMException && err.name === "AbortError") return;
      if (seq !== fetchSeqRef.current) return;
      setFetchError(err);
    } finally {
      if (seq === fetchSeqRef.current) {
        setFetching(false);
      }
    }
  }

  const selectedMap = useMemo(() => new Map(selected.map((m) => [m.id, m])), [selected]);
  const remoteMap = useMemo(() => new Map(remoteModels.map((m) => [m.id, m])), [remoteModels]);

  // 已勾選但不在遠端清單中的模型置頂，並標記 customTag
  const pinnedCustom = useMemo(
    () => selected.filter((m) => !remoteMap.has(m.id)),
    [selected, remoteMap],
  );

  const query = search.trim().toLowerCase();
  const filteredPinned = useMemo(
    () =>
      query
        ? pinnedCustom.filter(
            (m) =>
              m.id.toLowerCase().includes(query) ||
              (m.display_name?.toLowerCase().includes(query) ?? false),
          )
        : pinnedCustom,
    [pinnedCustom, query],
  );
  const filteredRemote = useMemo(
    () =>
      query
        ? remoteModels.filter(
            (m) =>
              m.id.toLowerCase().includes(query) ||
              (m.display_name?.toLowerCase().includes(query) ?? false),
          )
        : remoteModels,
    [remoteModels, query],
  );

  const filteredItems = useMemo(
    () => [...filteredPinned, ...filteredRemote],
    [filteredPinned, filteredRemote],
  );

  function toEntry(m: ProviderModel): ProviderModel {
    return m.display_name ? { id: m.id, display_name: m.display_name } : { id: m.id };
  }

  function toggleModel(m: ProviderModel) {
    if (selectedMap.has(m.id)) {
      onChange(selected.filter((x) => x.id !== m.id));
    } else {
      onChange([...selected, toEntry(m)]);
    }
  }

  function selectFiltered() {
    if (filteredItems.length === 0) return;
    const next = [...selected];
    for (const m of filteredItems) {
      if (!selectedMap.has(m.id)) next.push(toEntry(m));
    }
    onChange(next);
  }

  function clearFiltered() {
    if (filteredItems.length === 0) return;
    const drop = new Set(filteredItems.map((m) => m.id));
    onChange(selected.filter((m) => !drop.has(m.id)));
  }

  function addManualModels() {
    const tokens = manualInput
      .split(",")
      .map((s) => s.trim())
      .filter(Boolean);
    if (tokens.length === 0) return;
    const next = [...selected];
    const seen = new Set(selected.map((m) => m.id));
    for (const tok of tokens) {
      if (!seen.has(tok)) {
        seen.add(tok);
        const remote = remoteMap.get(tok);
        next.push(remote ? toEntry(remote) : { id: tok });
      }
    }
    onChange(next);
    setManualInput("");
  }

  const hasAnyList = pinnedCustom.length > 0 || remoteModels.length > 0;

  return (
    <div className="models-picker">
      <div className="models-picker__toolbar">
        <Button
          type="button"
          variant="outline"
          disabled={disabled || fetching}
          onClick={() => void runDiscover()}
        >
          {fetching
            ? t("settings.services.modelsPicker.fetching")
            : t("settings.services.modelsPicker.fetch")}
        </Button>
        {selected.length > 0 && (
          <Button type="button" variant="text" disabled={disabled} onClick={() => onChange([])}>
            {t("settings.services.modelsPicker.clearScope")}
          </Button>
        )}
      </div>

      {latencyMs !== null && (
        <p className="settings-note" data-kind="ok" role="status">
          {t("settings.services.modelsPicker.fetchedSummary", {
            count: remoteModels.length,
            ms: latencyMs,
          })}
        </p>
      )}
      {fetchError !== undefined && <ErrorCallout error={fetchError} />}

      <p className="settings-note" role="status">
        {selected.length > 0
          ? t("settings.services.modelsPicker.selectedCount", { count: selected.length })
          : t("settings.services.modelsPicker.unrestrictedHint")}
      </p>

      {hasAnyList ? (
        <>
          <div className="models-picker__filter">
            <TextField
              label={t("settings.services.modelsPicker.searchLabel")}
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder={t("settings.services.modelsPicker.searchPlaceholder")}
              disabled={disabled}
            />
            <div className="models-picker__batch">
              <Button
                type="button"
                variant="outline"
                disabled={disabled || filteredItems.length === 0}
                onClick={selectFiltered}
              >
                {t("settings.services.modelsPicker.selectFiltered")}
              </Button>
              <Button
                type="button"
                variant="text"
                disabled={disabled || filteredItems.length === 0}
                onClick={clearFiltered}
              >
                {t("settings.services.modelsPicker.clearFiltered")}
              </Button>
            </div>
          </div>

          <ul className="models-picker__list">
            {filteredPinned.map((m) => (
              <li key={`custom:${m.id}`} className="models-picker__item">
                <label className="settings-check">
                  <input
                    type="checkbox"
                    checked={selectedMap.has(m.id)}
                    disabled={disabled}
                    onChange={() => toggleModel(m)}
                  />
                  <span className="models-picker__id">{m.id}</span>
                  <span className="models-picker__tag">
                    {t("settings.services.modelsPicker.customTag")}
                  </span>
                </label>
              </li>
            ))}
            {filteredRemote.map((m) => {
              const display =
                m.display_name && m.display_name !== m.id ? m.display_name : undefined;
              return (
                <li key={m.id} className="models-picker__item">
                  <label className="settings-check">
                    <input
                      type="checkbox"
                      checked={selectedMap.has(m.id)}
                      disabled={disabled}
                      onChange={() => toggleModel(m)}
                    />
                    <span className="models-picker__id">
                      {display ? `${display} (${m.id})` : m.id}
                    </span>
                    {m.deprecated && (
                      <span className="models-picker__tag">
                        {t("common.deprecatedModel", { label: "" }).trim()}
                      </span>
                    )}
                  </label>
                </li>
              );
            })}
          </ul>
        </>
      ) : (
        <p className="settings-panel__description">{t("settings.services.modelsPicker.empty")}</p>
      )}

      <div className="models-picker__manual">
        <TextField
          label={t("settings.services.modelsPicker.manualLabel")}
          value={manualInput}
          onChange={(e) => setManualInput(e.target.value)}
          placeholder={t("settings.services.modelsPicker.manualPlaceholder")}
          disabled={disabled}
          onKeyDown={(e) => {
            if (e.key === "Enter") {
              e.preventDefault();
              addManualModels();
            }
          }}
        />
        <Button
          type="button"
          variant="outline"
          disabled={disabled || manualInput.trim() === ""}
          onClick={addManualModels}
        >
          {t("settings.services.modelsPicker.manualAdd")}
        </Button>
      </div>
    </div>
  );
}
