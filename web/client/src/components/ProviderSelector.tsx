// Provider 選擇器（Issue #50）：訂閱 GET /api/providers 目錄並依 kind 與實際 type 過濾（GEM-R1）；
// 目錄空白或載入失敗時自動降級為 <TextField> + KNOWN_PROVIDERS datalist，載入中聚焦即鎖定 manualMode；
// 啟用 allowManualFallback 時可於清單與手動輸入間切換並維持焦點。
import { useEffect, useId, useMemo, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import type { ProviderKind } from "../api/useProviderModels";
import { useProvidersCatalog } from "../api/useProviders";
import { Button } from "./Button";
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
  kind?: ProviderKind | undefined;
  allowGemini?: boolean | undefined;
  extraProviders?: readonly (string | ProviderOptionItem)[] | undefined;
  emptyOptionLabel?: string | undefined;
  allowManualFallback?: boolean | undefined;
  hint?: ReactNode;
  error?: ReactNode;
  disabled?: boolean | undefined;
  required?: boolean | undefined;
  maxLength?: number | undefined;
  placeholder?: string | undefined;
  name?: string | undefined;
  className?: string | undefined;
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
  const selectRef = useRef<HTMLSelectElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const pendingFocusRef = useRef<"select" | "input" | null>(null);

  const catalogTypeById = useMemo(() => {
    const map = new Map<string, string>();
    for (const p of catalogQuery.data?.providers ?? []) {
      if (p.kind === kind) {
        map.set(p.id, p.type);
      } else if (!map.has(p.id)) {
        map.set(p.id, p.type);
      }
    }
    return map;
  }, [catalogQuery.data, kind]);

  const catalogOptions = useMemo(() => {
    const isDisallowedGemini = (id: string) => {
      if (allowGemini) return false;
      const knownType = catalogTypeById.get(id);
      if (knownType === "gemini") return true;
      if (knownType !== undefined) return false;
      return id.trim().toLowerCase() === "gemini";
    };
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
      if (!id || seen.has(id) || isDisallowedGemini(id)) continue;
      seen.add(id);
      out.push({ value: id, label: optLabel });
    }
    return out;
  }, [catalogQuery.data, catalogTypeById, kind, allowGemini, extraProviders]);

  const hasCatalog = catalogOptions.length > 0 && !catalogQuery.isError;
  const showSelect = hasCatalog && (!allowManualFallback || !manualMode);

  useEffect(() => {
    if (pendingFocusRef.current === "input" && !showSelect) {
      pendingFocusRef.current = null;
      inputRef.current?.focus();
    } else if (pendingFocusRef.current === "select" && showSelect) {
      pendingFocusRef.current = null;
      selectRef.current?.focus();
    }
  }, [showSelect]);

  const datalistValues = useMemo(() => {
    const isDisallowedGemini = (id: string) => {
      if (allowGemini) return false;
      const knownType = catalogTypeById.get(id);
      if (knownType === "gemini") return true;
      if (knownType !== undefined) return false;
      return id.trim().toLowerCase() === "gemini";
    };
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
      if (id && !seen.has(id) && !isDisallowedGemini(id)) {
        seen.add(id);
        out.push(id);
      }
    }
    return out;
  }, [catalogTypeById, kind, allowGemini, extraProviders]);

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

  function toggleMode() {
    const nextManual = showSelect;
    pendingFocusRef.current = nextManual ? "input" : "select";
    setManualState({ key: scopeKey, manual: nextManual });
  }

  function lockManualWhileLoading() {
    if (!hasCatalog && catalogQuery.isPending && !manualMode) {
      setManualState({ key: scopeKey, manual: true });
    }
  }

  return (
    <div className={["provider-selector", className].filter(Boolean).join(" ")}>
      {showSelect ? (
        <SelectField
          ref={selectRef}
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
            ref={inputRef}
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
      {allowManualFallback && hasCatalog && (
        <div className="model-selector__actions">
          <Button
            type="button"
            variant="text"
            className="model-selector__toggle"
            disabled={disabled}
            onClick={toggleMode}
          >
            {showSelect
              ? t("modelSelector.switchToManualProvider")
              : t("modelSelector.switchToSelect")}
          </Button>
        </div>
      )}
    </div>
  );
}
