// 共用 ASS 字幕樣式預覽彈窗（Issue #51）：
// 供樣式列表頁、內建樣式比較、樣式編輯頁（放大預覽）、影音詳情輸出頁與處理方案編輯頁共用。
import { Link } from "@tanstack/react-router";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import type { Style, StylePatch } from "../pages/styles/styleModel";
import { AssStylePreview, type PreviewOptionsState } from "./AssStylePreview";
import { Button } from "./Button";
import { Dialog } from "./Dialog";
import { SelectField } from "./SelectField";

export interface AssStylePreviewModalProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  style: string;
  /** 傳入且長度 > 1 時顯示切換選單；編輯器放大模式省略以鎖定草稿樣式 */
  styles?: readonly Style[] | undefined;
  styleData?: Style | undefined;
  /** 未儲存草稿 patch（僅在 activeStyle === style 時生效） */
  patch?: StylePatch | undefined;
  disabled?: boolean | undefined;
  initialState?: Partial<PreviewOptionsState> | undefined;
  sampleDefaultLang?: string | undefined;
  sampleDefaultSourceLang?: string | undefined;
  onApplyStyle?: ((styleName: string) => void) | undefined;
  showEditLink?: boolean | undefined;
}

export function AssStylePreviewModal(props: AssStylePreviewModalProps) {
  if (!props.open) return null;
  return <AssStylePreviewModalContent {...props} />;
}

function AssStylePreviewModalContent({
  open,
  onOpenChange,
  style,
  styles,
  styleData,
  patch,
  disabled,
  initialState,
  sampleDefaultLang,
  sampleDefaultSourceLang,
  onApplyStyle,
  showEditLink = true,
}: AssStylePreviewModalProps) {
  const { t } = useTranslation();
  const [activeStyle, setActiveStyle] = useState(style);

  const canSwitch = !!styles && styles.length > 1;
  const activeStyleData =
    styles?.find((s) => s.name === activeStyle) ?? (activeStyle === style ? styleData : undefined);
  const isInitialStyle = activeStyle === style;
  const styleOptions = canSwitch
    ? [
        ...styles.map((s) => ({ value: s.name, label: s.name })),
        ...(styles.some((s) => s.name === activeStyle)
          ? []
          : [{ value: activeStyle, label: activeStyle }]),
      ]
    : [];

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      size="wide"
      title={t("styles.previewModalTitle", { name: activeStyle })}
      description={t("styles.previewModalDescription")}
      footer={
        <>
          {showEditLink && (
            <Link
              to="/styles/$id"
              params={{ id: activeStyle }}
              className="button button--text"
              onClick={() => onOpenChange(false)}
            >
              {t("styles.previewModalEdit")}
            </Link>
          )}
          {onApplyStyle && (
            <Button
              variant="primary"
              onClick={() => {
                onApplyStyle(activeStyle);
                onOpenChange(false);
              }}
            >
              {t("styles.previewModalApply")}
            </Button>
          )}
        </>
      }
    >
      {canSwitch && (
        <div className="style-preview-modal__picker">
          <SelectField
            label={t("styles.previewModalStyle")}
            value={activeStyle}
            onChange={(e) => setActiveStyle(e.target.value)}
            options={styleOptions}
          />
        </div>
      )}
      <AssStylePreview
        style={activeStyle}
        styleData={activeStyleData}
        patch={isInitialStyle ? patch : undefined}
        disabled={isInitialStyle ? disabled : false}
        initialState={initialState}
        sampleDefaultLang={sampleDefaultLang}
        sampleDefaultSourceLang={sampleDefaultSourceLang}
        showLangControls={true}
        showHeading={false}
      />
    </Dialog>
  );
}
