// Provider 選擇器（Issue #50）：訂閱 GET /api/providers 目錄並依 kind 與實際 type 過濾（GEM-R1）；
// 目錄空白或載入失敗時自動降級為 <TextField> + KNOWN_PROVIDERS datalist，載入中聚焦即鎖定 manualMode。
import { useId, useMemo, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type { ProviderKind } from "../api/useProviderModels";
import { useProvidersCatalog } from "../api/useProviders";
import { SelectField } from "./SelectField";
import { TextField } from "./TextField";

export interface ProviderOptionItem {
  id: string;
  label?: string;
}

export interface ProviderSelectorProps {
  label: ReactNode;
  value: string;
  onChange: (value: string) => void;
  kind?: ProviderKind;
  allowGemini?: boolean;
  extraProviders?: readonly (string | ProviderOptionItem)[];
  emptyOptionLabel?: string;
  allowManualFallback?: boolean;
  hint?: ReactNode;
  error?: ReactNode;
  disabled?: boolean;
  required?: boolean;
  maxLength?: number;
  placeholder?: string;
  name?: string;
  className?: string;
}

const FALLBACK_LLM = ["anthropic", "openai"] as const;
const FALLBACK_ASR = ["groq", "whisper-1", "mistral"] as const;
const FALLBACK_TRANSCRIPT = ["supadata"] as const;

function fallbackSuggestions(kind: ProviderKind, allowGemini: boolean): readonly string[] {
  if (kind === "asr") return FALLBACK_ASR;
  if (kind === "transcript") return FALLBACK_TRANSCRIPT;
  return allowGemini ? [...FALLBACK_LLM, "gemini"] : FALLBACK_LLM;
}

export function ProviderSelector({
  label,
  value,
  onChange,
  kind = "llm",
  allowGemini = false,
  extraProviders,
  emptyOptionLabel,
  allowManualFallback = true,
  hint,
  error,
  disabled,
  required,
  maxLength,
  placeholder,
  name,
  className,
}: ProviderSelectorProps) {
  const { t } = useTranslation();
  const datalistId = useId();
  const catalogQuery = useProvidersCatalog();

  const scopeKey = `${kind}:${allowGemini ? "1" : "0"}`;
  const [manualState, setManualState] = useState<{ key: string; manual: boolean }>({
    key: scopeKey,
    manual: false,
  });
  const manualMode = manualState.key === scopeKey ? manualState.manual : false;

  const catalogOptions = useMemo(() => {
    const out: { value: string; label: string }[] = [];
    const seen = new Set<string>();
    for (const p of catalogQuery.data?.providers ?? []) {
      if (p.kind !== kind) continue;
      if (!allowGemini && p.type === "gemini") continue;
      if (seen.has(p.id)) continue;
      seen.add(p.id);
      out.push({ value: p.id, label: p.id });
    }
    for (const extra of extraProviders ?? []) {
      const id = typeof extra === "string" ? extra : extra.id;
      const optLabel = typeof extra === "string" ? extra : (extra.label ?? extra.id);
      if (!id || seen.has(id)) continue;
      seen.add(id);
      out.push({ value: id, label: optLabel });
    }
    return out;
  }, [catalogQuery.data, kind, allowGemini, extraProviders]);

  const hasCatalog = catalogOptions.length > 0 && !catalogQuery.isError;
  const showSelect = hasCatalog && (!allowManualFallback || !manualMode);

  const datalistValues = useMemo(() => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const id of fallbackSuggestions(kind, allowGemini)) {
      if (!seen.has(id)) {
        seen.add(id);
        out.push(id);
      }
    }
    for (const extra of extraProviders ?? []) {
      const id = typeof extra === "string" ? extra : extra.id;
      if (id && !seen.has(id)) {
        seen.add(id);
        out.push(id);
      }
    }
    return out;
  }, [kind, allowGemini, extraProviders]);

  const selectOptions = useMemo(() => {
    const list: { value: string; label: string }[] = [
      { value: "", label: emptyOptionLabel ?? t("modelSelector.providerPlaceholder") },
    ];
    if (value !== "" && !catalogOptions.some((o) => o.value === value)) {
      list.push({
        value,
        label: t("modelSelector.unknownProviderOption", { provider: value }),
      });
    }
    list.push(...catalogOptions);
    return list;
  }, [catalogOptions, emptyOptionLabel, t, value]);

  function lockManualWhileLoading() {
    if (!hasCatalog && catalogQuery.isPending && !manualMode) {
      setManualState({ key: scopeKey, manual: true });
    }
  }

  return (
    <div className={["provider-selector", className].filter(Boolean).join(" ")}>
      {showSelect ? (
        <SelectField
          label={label}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          options={selectOptions}
          hint={hint}
          error={error}
          disabled={disabled}
          required={required}
          name={name}
        />
      ) : (
        <>
          <TextField
            label={label}
            value={value}
            list={datalistId}
            onFocus={lockManualWhileLoading}
            onChange={(e) => {
              lockManualWhileLoading();
              onChange(e.target.value);
            }}
            hint={hint}
            error={error}
            disabled={disabled}
            required={required}
            maxLength={maxLength}
            placeholder={placeholder}
            name={name}
            autoComplete="off"
          />
          <datalist id={datalistId}>
            {datalistValues.map((id) => (
              <option key={id} value={id} />
            ))}
          </datalist>
        </>
      )}
    </div>
  );
}
