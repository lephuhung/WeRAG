"use client";

import { useEffect, useRef, useState } from "react";
import { IconDownload } from "@/components/icons";
import { useToast } from "@/components/toast";
import { downloadConversation } from "@/lib/api/chat";
import { useT } from "@/lib/i18n";
import { userErrorMessage } from "@/lib/user-error";

/* File name when a proxy drops Content-Disposition — the server's rule
 * (answerdocx.ConversationFileName), simplified. */
function fallbackName(title: string, format: "docx" | "md"): string {
  const q = Array.from(
    title
      .replace(/[\u202a-\u202e\u2066-\u2069]/g, "")
      .replace(/[\u0000-\u001f\u007f\\/:*?"<>|]/g, " ")
      .split(/\s+/)
      .filter(Boolean)
      .join(" "),
  )
    .slice(0, 60)
    .join("")
    .replace(/[ .]+$/, "");
  return q ? `Cuộc trò chuyện - ${q}.${format}` : `Cuộc trò chuyện WeRAG.${format}`;
}

/** Header action: download the whole conversation as .docx (or .md).
 * Disabled while an answer is streaming: the half-written answer would be
 * exported as unfinished. */
export function ConversationExportMenu({ sessionId, title, disabled }: { sessionId: string; title: string; disabled?: boolean }) {
  const { t } = useT();
  const toast = useToast();
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const rootRef = useRef<HTMLDivElement>(null);

  // an answer starting to stream closes the menu (its button is disabled)
  useEffect(() => {
    if (disabled) setOpen(false);
  }, [disabled]);

  useEffect(() => {
    if (!open) return;
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false);
    };
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    document.addEventListener("mousedown", onDown);
    window.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("mousedown", onDown);
      window.removeEventListener("keydown", onKey);
    };
  }, [open]);

  const download = async (format: "docx" | "md") => {
    if (busy) return;
    setOpen(false);
    setBusy(true);
    try {
      const { blob, fileName } = await downloadConversation(sessionId, format);
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = fileName || fallbackName(title, format);
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      toast.error(userErrorMessage(e, t, "chat.export.failed", { prefix: true }));
    } finally {
      setBusy(false);
    }
  };

  const item = "flex w-full items-center gap-2 rounded-[8px] px-3 py-2 text-left text-[13px] text-ink hover:bg-surface-strong";
  return (
    <div ref={rootRef} className="relative shrink-0">
      <button
        type="button"
        className="flex h-7 w-7 items-center justify-center rounded-full border border-hairline text-body hover:border-ink hover:text-ink disabled:opacity-50"
        aria-haspopup="menu"
        aria-expanded={open}
        aria-busy={busy}
        disabled={disabled || busy}
        title={t("chat.export.title")}
        aria-label={t("chat.export.title")}
        onClick={() => setOpen((o) => !o)}
      >
        <IconDownload className="h-3.5 w-3.5" />
      </button>
      {open && (
        <div role="menu" className="card absolute right-0 top-full z-[60] mt-1 w-[260px] p-1.5 shadow-[0_4px_16px_rgba(0,0,0,0.08)]">
          <button type="button" role="menuitem" className={item} onClick={() => void download("docx")}>
            {t("chat.export.docx")}
          </button>
          <button type="button" role="menuitem" className={item} onClick={() => void download("md")}>
            {t("chat.export.md")}
          </button>
          <p className="caption px-3 pb-1 pt-1 text-muted-soft">{t("chat.export.hint")}</p>
        </div>
      )}
    </div>
  );
}
