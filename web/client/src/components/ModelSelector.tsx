// 模型選擇器（Issue #50）：有可用模型清單時呈現原生 <select>，並支援一鍵切換為手動輸入；
// 目錄載入中若使用者已聚焦或開始輸入，鎖定 manualMode 避免非同步清單抵達後卸載 <input> 造成失焦。
import { useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useTranslation } from "react-i18next";

import {
  useProviderModelOptions,
  type ProviderKind,
  type ProviderModel,
} from "../api/useProviderModels";
import { Button } from "./Button";
import { ModelDatalist } from "./ModelDatalist";
import { SelectField } from "./SelectField";
import { TextField } from "./TextField";

export interface ModelSelectorProps {
  label: ReactNode;
  value: string;
  onChange: (value: string) => void;
  provider?: string | undefined;
  kind?: ProviderKind | undefined;
  allowGemini?: boolean | undefined;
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

function modelOptionLabel(m: ProviderModel, t: ReturnType<typeof useTranslation>["t"]): string {
  const base = m.display_name && m.display_name !== m.id ? `${m.display_name} (${m.id})` : m.id;
  return m.deprecated ? t("common.deprecatedModel", { label: base }) : base;
}

export function ModelSelector({
  label,
  value,
  onChange,
  provider,
  kind = "llm",
  allowGemini = false,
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
}: ModelSelectorProps) {
  const { t } = useTranslation();
  const datalistId = useId();
  const normalizedProvider = provider?.trim() ?? "";
  const scopeKey = `${kind}:${normalizedProvider}:${allowGemini ? "1" : "0"}`;

  const { models, scoped, isLoading } = useProviderModelOptions(normalizedProvider || undefined, {
    kind,
    allowGemini,
  });

  const [manualState, setManualState] = useState<{ key: string; manual: boolean }>({
    key: scopeKey,
    manual: false,
  });
  const manualMode = manualState.key === scopeKey ? manualState.manual : false;

  const selectRef = useRef<HTMLSelectElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const pendingFocusRef = useRef<"select" | "input" | null>(null);

  const hasModels = models.length > 0;
  const showSelect = hasModels && (!allowManualFallback || !manualMode);

  useEffect(() => {
    const target = pendingFocusRef.current;
    if (!target) return;
    if (target === "select" && showSelect) {
      pendingFocusRef.current = null;
      selectRef.current?.focus();
    } else if (target === "input" && !showSelect) {
      pendingFocusRef.current = null;
      inputRef.current?.focus();
    }
  }, [showSelect]);

  const inList = value !== "" && models.some((m) => m.id === value);
  const isMissing = value !== "" && !inList;

  let statusHint: string | undefined;
  if (showSelect) {
    if (isMissing && scoped) {
      statusHint = t("modelSelector.outOfScopeHint");
    } else if (scoped) {
      statusHint = t("modelSelector.scopedHint", { count: models.length });
    }
  } else if (!hasModels && normalizedProvider !== "") {
    statusHint = isLoading ? t("modelSelector.loading") : t("modelSelector.fallbackHint");
  } else if (hasModels && isMissing && scoped) {
    statusHint = t("modelSelector.outOfScopeHint");
  }

  const combinedHint =
    hint && statusHint ? (
      <>
        {hint} {statusHint}
      </>
    ) : (
      (hint ?? statusHint)
    );

  const options = (() => {
    const list: { value: string; label: string }[] = [
      { value: "", label: emptyOptionLabel ?? t("modelSelector.selectPlaceholder") },
    ];
    if (isMissing) {
      list.push({
        value,
        label: scoped
          ? t("modelSelector.outOfScopeOption", { model: value })
          : t("modelSelector.customOption", { model: value }),
      });
    }
    for (const m of models) {
      list.push({ value: m.id, label: modelOptionLabel(m, t) });
    }
    return list;
  })();

  function toggleMode() {
    const nextManual = showSelect;
    pendingFocusRef.current = nextManual ? "input" : "select";
    setManualState({ key: scopeKey, manual: nextManual });
  }

  function lockManualWhileLoading() {
    if (!hasModels && isLoading && !manualMode) {
      setManualState({ key: scopeKey, manual: true });
    }
  }

  return (
    <div className={["model-selector", className].filter(Boolean).join(" ")}>
      {showSelect ? (
        <SelectField
          ref={selectRef}
          label={label}
          value={value}
          onChange={(e) => onChange(e.target.value)}
          options={options}
          hint={combinedHint}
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
            list={hasModels ? datalistId : undefined}
            onFocus={lockManualWhileLoading}
            onChange={(e) => {
              lockManualWhileLoading();
              onChange(e.target.value);
            }}
            hint={combinedHint}
            error={error}
            disabled={disabled}
            required={required}
            maxLength={maxLength}
            placeholder={placeholder}
            name={name}
            autoComplete="off"
          />
          {hasModels && <ModelDatalist id={datalistId} models={models} />}
        </>
      )}
      {allowManualFallback && hasModels && (
        <div className="model-selector__actions">
          <Button
            type="button"
            variant="text"
            className="model-selector__toggle"
            disabled={disabled}
            onClick={toggleMode}
          >
            {showSelect ? t("modelSelector.switchToManual") : t("modelSelector.switchToSelect")}
          </Button>
        </div>
      )}
    </div>
  );
}
