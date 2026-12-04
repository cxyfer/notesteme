// 純字幕項目（sub:）關聯媒體與重新對齊時間軸的對話框。
import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState, type FormEvent } from "react";
import { useTranslation } from "react-i18next";

import { api, apiPath } from "../../api/client";
import { queryKeys } from "../../api/queryKeys";
import type { components } from "../../api/schema";
import { Button, Dialog, ErrorCallout, useToast } from "../../components";

type ItemAttachedMedia = components["schemas"]["ItemAttachedMedia"];

type Mode = "upload" | "path" | "url" | "retime";

export interface AttachMediaDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  itemId: string;
  attachedMedia?: ItemAttachedMedia | null;
}

export function AttachMediaDialog({
  open,
  onOpenChange,
  itemId,
  attachedMedia,
}: AttachMediaDialogProps) {
  const { t } = useTranslation();
  const id = useId();
  const qc = useQueryClient();
  const toast = useToast();

  const [mode, setMode] = useState<Mode>("upload");
  const [file, setFile] = useState<File | null>(null);
  const [path, setPath] = useState("");
  const [url, setUrl] = useState("");
  const [offsetText, setOffsetText] = useState("");
  const [alignSilence, setAlignSilence] = useState(false);

  const hasLocalMedia = attachedMedia?.kind === "local" || attachedMedia?.kind === "upload";
  const canAlignSilence =
    mode === "upload" || mode === "path" || (mode === "retime" && hasLocalMedia);

  const parsedOffset = (): number | undefined => {
    const trimmed = offsetText.trim();
    if (trimmed === "") return undefined;
    const n = Number(trimmed);
    return Number.isInteger(n) ? n : undefined;
  };
  const offsetValid = offsetText.trim() === "" || Number.isInteger(Number(offsetText.trim()));

  const invalidateItem = () => {
    void qc.invalidateQueries({ queryKey: queryKeys.items.details() });
    void qc.invalidateQueries({ queryKey: queryKeys.items.cuesOf(itemId) });
    void qc.invalidateQueries({ queryKey: queryKeys.items.artifacts(itemId) });
    void qc.invalidateQueries({ queryKey: ["artifact-content"] });
    void qc.invalidateQueries({ queryKey: queryKeys.items.allFrames() });
    void qc.invalidateQueries({ queryKey: queryKeys.items.allNotes() });
    void qc.invalidateQueries({ queryKey: queryKeys.items.lists() });
  };

  const reset = () => {
    setFile(null);
    setPath("");
    setUrl("");
    setOffsetText("");
    setAlignSilence(false);
  };

  const submit = useMutation({
    mutationFn: async () => {
      const offset = parsedOffset();
      const align = canAlignSilence && alignSilence;
      if (mode === "retime") {
        const res = await api.post<"/api/items/{id}/subtitles/retime">(
          apiPath("/api/items/{id}/subtitles/retime", { id: itemId }),
          {
            body: {
              ...(offset !== undefined ? { offset_ms: offset } : {}),
              ...(align ? { align_silence: true } : {}),
            },
          },
        );
        return { kind: "retime" as const, updated: res?.updated_count ?? 0 };
      }
      if (mode === "upload") {
        if (!file) throw new Error("missing file");
        const fd = new FormData();
        fd.append("file", file);
        if (offset !== undefined) fd.append("offset_ms", String(offset));
        if (align) fd.append("align_silence", "true");
        await api.post<"/api/items/{id}/media">(apiPath("/api/items/{id}/media", { id: itemId }), {
          body: fd,
        });
        return { kind: "attach" as const, updated: 0 };
      }
      await api.post<"/api/items/{id}/media">(apiPath("/api/items/{id}/media", { id: itemId }), {
        body: {
          ...(mode === "path" ? { path: path.trim() } : { url: url.trim() }),
          ...(offset !== undefined ? { offset_ms: offset } : {}),
          ...(align ? { align_silence: true } : {}),
        },
      });
      return { kind: "attach" as const, updated: 0 };
    },
    onSuccess: (res) => {
      invalidateItem();
      toast.show({
        title:
          res.kind === "retime"
            ? t("item.attachMedia.retimeDone", { count: res.updated })
            : t("item.attachMedia.done"),
      });
      reset();
      onOpenChange(false);
    },
  });

  const canSubmit = (() => {
    if (submit.isPending || !offsetValid) return false;
    switch (mode) {
      case "upload":
        return file !== null;
      case "path":
        return path.trim() !== "";
      case "url":
        return url.trim() !== "";
      case "retime":
        return parsedOffset() !== undefined || (canAlignSilence && alignSilence);
    }
  })();

  const handleOpenChange = (next: boolean) => {
    if (!next && submit.isPending) {
      return;
    }
    if (!next) {
      setFile(null);
      submit.reset();
    }
    onOpenChange(next);
  };

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (canSubmit) submit.mutate();
  };

  const modes: { key: Mode; label: string }[] = [
    { key: "upload", label: t("item.attachMedia.modes.upload") },
    { key: "path", label: t("item.attachMedia.modes.path") },
    { key: "url", label: t("item.attachMedia.modes.url") },
    { key: "retime", label: t("item.attachMedia.modes.retime") },
  ];

  return (
    <Dialog
      open={open}
      onOpenChange={handleOpenChange}
      title={t("item.attachMedia.title")}
      description={t("item.attachMedia.description")}
      footer={
        <Button variant="primary" disabled={!canSubmit} onClick={() => submit.mutate()}>
          {mode === "retime"
            ? t("item.attachMedia.submitRetime")
            : t("item.attachMedia.submitAttach")}
        </Button>
      }
    >
      <form className="form" onSubmit={handleSubmit}>
        <fieldset className="field">
          <legend className="field__label">{t("item.attachMedia.modeLabel")}</legend>
          <div className="segmented" role="radiogroup" aria-label={t("item.attachMedia.modeLabel")}>
            {modes.map((m) => (
              <button
                key={m.key}
                type="button"
                role="radio"
                className="segmented__option"
                aria-checked={mode === m.key}
                disabled={submit.isPending}
                onClick={() => {
                  if (submit.isPending) return;
                  setMode(m.key);
                  setFile(null);
                  submit.reset();
                }}
              >
                {m.label}
              </button>
            ))}
          </div>
        </fieldset>

        {mode === "upload" && (
          <div className="field">
            <label className="field__label" htmlFor={`${id}-file`}>
              {t("item.attachMedia.fileLabel")}
            </label>
            <input
              id={`${id}-file`}
              type="file"
              accept="video/*,audio/*,.mp4,.m4a,.mp3,.mkv,.webm,.ogg,.opus,.wav,.flac,.mov,.aac"
              onChange={(e) => setFile(e.target.files?.[0] ?? null)}
            />
          </div>
        )}

        {mode === "path" && (
          <div className="field">
            <label className="field__label" htmlFor={`${id}-path`}>
              {t("item.attachMedia.pathLabel")}
            </label>
            <input
              id={`${id}-path`}
              type="text"
              className="field__input"
              value={path}
              placeholder={t("item.attachMedia.pathPlaceholder")}
              onChange={(e) => setPath(e.target.value)}
            />
          </div>
        )}

        {mode === "url" && (
          <div className="field">
            <label className="field__label" htmlFor={`${id}-url`}>
              {t("item.attachMedia.urlLabel")}
            </label>
            <input
              id={`${id}-url`}
              type="url"
              className="field__input"
              value={url}
              placeholder={t("item.attachMedia.urlPlaceholder")}
              onChange={(e) => setUrl(e.target.value)}
            />
          </div>
        )}

        <div className="field">
          <label className="field__label" htmlFor={`${id}-offset`}>
            {t("item.attachMedia.offsetLabel")}
          </label>
          <input
            id={`${id}-offset`}
            type="number"
            step="100"
            className="field__input"
            value={offsetText}
            placeholder={t("item.attachMedia.offsetPlaceholder")}
            onChange={(e) => setOffsetText(e.target.value)}
          />
          <p className="field__hint secondary">{t("item.attachMedia.offsetHint")}</p>
        </div>

        <div className="field">
          <label className="check-row" htmlFor={`${id}-align`}>
            <input
              id={`${id}-align`}
              type="checkbox"
              checked={canAlignSilence && alignSilence}
              disabled={!canAlignSilence}
              onChange={(e) => setAlignSilence(e.target.checked)}
            />
            <span>{t("item.attachMedia.alignLabel")}</span>
          </label>
          {!canAlignSilence && (
            <p className="field__hint secondary">{t("item.attachMedia.alignDisabledHint")}</p>
          )}
        </div>
      </form>
      {submit.isError && <ErrorCallout error={submit.error} />}
    </Dialog>
  );
}
