"use client";

/* Slim warning above the composer while this server cannot reach the
 * upstream (central) legal store: GET /upstream/status says
 * enabled && !available. Servers without an upstream (enabled:false, or the
 * route absent → the call fails) never show anything and are not polled:
 * one call on mount only. Refreshed after each finished turn; otherwise the
 * next check is armed after each refresh: 60 s later, 20 s later while the
 * upstream is down (the server probes for recovery at most every 30 s), and
 * only while the tab is visible. Dismissible per chat session; the new-chat
 * page uses NEW_CHAT_BANNER_KEY and hands a dismissal on to the session it
 * creates (carryUpstreamBannerDismissal). */

import { useCallback, useEffect, useRef, useState } from "react";
import { IconClose } from "@/components/icons";
import { getUpstreamStatus, type UpstreamStatus } from "@/lib/api/upstream";
import { useT } from "@/lib/i18n";

const POLL_MS = 60_000;
const POLL_DOWN_MS = 20_000;

/** Dismissal key of the new-chat page (no session id yet). */
export const NEW_CHAT_BANNER_KEY = "new";

/* Sessions whose banner was dismissed (kept across remounts of the chat). */
const dismissedSessions = new Set<string>();

/** A banner dismissed on the new-chat page stays dismissed in the session
 * that page creates. */
export function carryUpstreamBannerDismissal(sessionId: string) {
  if (sessionId && dismissedSessions.has(NEW_CHAT_BANNER_KEY)) dismissedSessions.add(sessionId);
}

function clearTimer(ref: { current: number | null }) {
  if (ref.current !== null) {
    window.clearTimeout(ref.current);
    ref.current = null;
  }
}

export function useUpstreamStatus(busy: boolean): UpstreamStatus | null {
  const [status, setStatus] = useState<UpstreamStatus | null>(null);
  const inflightRef = useRef(false);
  const aliveRef = useRef(true);
  const timerRef = useRef<number | null>(null);
  /* the armed check fell while the tab was hidden: run it on return */
  const dueRef = useRef(false);
  const enabledRef = useRef(false);

  const refresh = useCallback(async () => {
    if (inflightRef.current) return;
    inflightRef.current = true;
    dueRef.current = false;
    let next: UpstreamStatus | null = null;
    try {
      const res = await getUpstreamStatus();
      const d = res?.data;
      next = d && typeof d.enabled === "boolean" ? { enabled: d.enabled, available: Boolean(d.available) } : null;
    } catch {
      // a failed status call shows nothing (and stops polling)
      next = null;
    } finally {
      inflightRef.current = false;
    }
    if (!aliveRef.current) return;
    enabledRef.current = Boolean(next?.enabled);
    setStatus(next);
    // the next check counts from this one
    clearTimer(timerRef);
    if (!next?.enabled) return;
    timerRef.current = window.setTimeout(
      () => {
        timerRef.current = null;
        if (typeof document !== "undefined" && document.visibilityState !== "visible") {
          dueRef.current = true;
          return;
        }
        void refresh();
      },
      next.available ? POLL_MS : POLL_DOWN_MS,
    );
  }, []);

  // on mount; a check that fell due while hidden runs when the tab returns
  useEffect(() => {
    aliveRef.current = true;
    void refresh();
    const onVisible = () => {
      if (dueRef.current && enabledRef.current && document.visibilityState === "visible") void refresh();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      aliveRef.current = false;
      clearTimer(timerRef);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [refresh]);

  // after each finished turn
  const wasBusy = useRef(busy);
  useEffect(() => {
    if (wasBusy.current && !busy && enabledRef.current) void refresh();
    wasBusy.current = busy;
  }, [busy, refresh]);

  return status;
}

export function UpstreamStatusBanner({
  sessionId,
  busy,
  compact = false,
}: {
  sessionId: string;
  busy: boolean;
  compact?: boolean;
}) {
  const { t } = useT();
  const status = useUpstreamStatus(busy);
  const [, bump] = useState(0);
  if (!status?.enabled || status.available || dismissedSessions.has(sessionId)) return null;
  return (
    <div
      className={`${compact ? "text-[12px]" : "text-[12.5px]"} mb-2 flex items-start gap-2 rounded-lg border border-warning/30 bg-warning-surface px-3 py-2 text-warning`}
      role="status"
    >
      <span className="flex-1">{t("upstream.banner")}</span>
      <button
        type="button"
        className="opacity-80 hover:opacity-100"
        aria-label={t("upstream.bannerDismiss")}
        title={t("upstream.bannerDismiss")}
        onClick={() => {
          dismissedSessions.add(sessionId);
          bump((n) => n + 1);
        }}
      >
        <IconClose className="h-3.5 w-3.5" />
      </button>
    </div>
  );
}
