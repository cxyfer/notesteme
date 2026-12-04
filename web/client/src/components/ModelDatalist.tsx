// 模型輸入框搭配的 <datalist> 建議清單，保留自由輸入自訂模型 ID 的彈性。
import { useTranslation } from "react-i18next";

import type { ProviderModel } from "../api/useProviderModels";

export interface ModelDatalistProps {
  id: string;
  models: readonly ProviderModel[];
}

export function ModelDatalist({ id, models }: ModelDatalistProps) {
  const { t } = useTranslation();
  return (
    <datalist id={id}>
      {models.map((m) => {
        const display = m.display_name && m.display_name !== m.id ? m.display_name : undefined;
        const label = m.deprecated
          ? t("common.deprecatedModel", { label: display ?? m.id })
          : display;
        return <option key={m.id} value={m.id} label={label} />;
      })}
    </datalist>
  );
}
