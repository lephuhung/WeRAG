/* Copy controls that say at the button whether the copy worked: a done or
 * failed label for a moment, a screen-reader announcement, and on failure
 * an error toast telling the person to copy by hand. */
"use client";

import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { copyToClipboard } from "@/lib/clipboard";
import {
  COPY_FEEDBACK_MS,
  copyReset,
  copyResult,
  copyStatusFor,
  initialCopyFeedback,
  type CopyStatus,
} from "@/lib/copy-feedback";
import { useT } from "@/lib/i18n";
import { useToast } from "@/components/toast";
import { IconCheck, IconClose } from "@/components/icons";

/** Copy with feedback. Pass a key when one hook serves a list of controls. */
export function useCopyFeedback() {
  const { t } = useT();
  const toast = useToast();
  const [state, setState] = useState(initialCopyFeedback);
  const seq = useRef(0);
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null);
  const mounted = useRef(true);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      if (timer.current) clearTimeout(timer.current);
    };
  }, []);

  const copy = useCallback(
    async (text: string, key: string | null = null): Promise<boolean> => {
      const ok = await copyToClipboard(text);
      if (!mounted.current) return ok;
      const n = ++seq.current;
      setState(copyResult(ok, key, n));
      if (timer.current) clearTimeout(timer.current);
      timer.current = setTimeout(() => setState((s) => copyReset(s, n)), COPY_FEEDBACK_MS);
      if (!ok) toast.error(t("common.copyFailedHint"));
      return ok;
    },
    [t, toast],
  );

  const statusFor = useCallback((key: string | null = null) => copyStatusFor(state, key), [state]);
  return { copy, statusFor, status: copyStatusFor(state, state.key) };
}

/** Visually hidden live region announcing a copy result. */
export function CopyStatusAnnouncer({ status }: { status: CopyStatus }) {
  const { t } = useT();
  return (
    <span className="sr-only" role="status" aria-live="polite">
      {status === "copied" ? t("common.copied") : status === "failed" ? t("common.copyFailed") : ""}
    </span>
  );
}

/** A text button that copies `text`. The three labels share one grid cell,
 * so the button keeps the width of the longest and the row never jumps. */
export function CopyButton({
  text,
  label,
  className = "btn btn-outline btn-sm",
  tone = "plain",
  onResult,
}: {
  text: string;
  label: string;
  className?: string;
  /** "filled" for btn-primary: state colours on a filled background read
   * worse than its own text colour, so there the icon + label carry it. */
  tone?: "plain" | "filled";
  onResult?: (ok: boolean) => void;
}) {
  const { t } = useT();
  const { copy, statusFor } = useCopyFeedback();
  const status = statusFor();
  const stateColor =
    tone === "filled" ? "" : status === "copied" ? "text-success" : status === "failed" ? "text-error" : "";
  const faces: { id: CopyStatus; node: ReactNode }[] = [
    { id: "idle", node: label },
    {
      id: "copied",
      node: (
        <>
          <IconCheck className="h-3.5 w-3.5" /> {t("common.copied")}
        </>
      ),
    },
    {
      id: "failed",
      node: (
        <>
          <IconClose className="h-3.5 w-3.5" /> {t("common.copyFailed")}
        </>
      ),
    },
  ];
  return (
    <>
      <button
        type="button"
        className={`${className} ${stateColor}`}
        onClick={() => void copy(text).then((ok) => onResult?.(ok))}
      >
        <span className="inline-grid">
          {faces.map((f) => (
            <span
              key={f.id}
              aria-hidden={f.id !== status}
              className={`col-start-1 row-start-1 inline-flex items-center justify-center gap-1.5 ${
                f.id === status ? "" : "invisible"
              }`}
            >
              {f.node}
            </span>
          ))}
        </span>
      </button>
      <CopyStatusAnnouncer status={status} />
    </>
  );
}
