"use client";

/* Slim warning above the composer while this server cannot reach the
 * upstream (central) legal store: GET /upstream/status says
 * enabled && !available. Servers without an upstream (enabled:false, or the
 * route absent → the call fails) never show anything and are not polled:
 * one call on mount only. Refreshed after each finished turn and at most
 * every 60 s while the tab is visible. Dismissible per chat session. */

import { useCallback, useEffect, useRef, useState } from "react";
import { IconClose } from "@/components/icons";
import { getUpstreamStatus, type UpstreamStatus } from "@/lib/api/upstream";
import { useT } from "@/lib/i18n";

const POLL_MS = 60_000;

/* Sessions whose banner was dismissed (kept across remounts of the chat). */
const dismissedSessions = new Set<string>();

export function useUpstreamStatus(busy: boolean): UpstreamStatus | null {
  const [status, setStatus] = useState<UpstreamStatus | null>(null);
  const enabledRef = useRef(false);
  const lastAtRef = useRef(0);
  const inflightRef = useRef(false);
  const aliveRef = useRef(true);

  const refresh = useCallback(async () => {
    if (inflightRef.current) return;
    inflightRef.current = true;
    lastAtRef.current = Date.now();
    try {
      const res = await getUpstreamStatus();
      const d = res?.data;
      if (!aliveRef.current) return;
      const next = d && typeof d.enabled === "boolean" ? { enabled: d.enabled, available: Boolean(d.available) } : null;
      enabledRef.current = Boolean(next?.enabled);
      setStatus(next);
    } catch {
      // a failed status call shows nothing (and stops polling)
      if (!aliveRef.current) return;
      enabledRef.current = false;
      setStatus(null);
    } finally {
      inflightRef.current = false;
    }
  }, []);

  // on mount; then every 60 s while visible, only when an upstream exists
  useEffect(() => {
    aliveRef.current = true;
    void refresh();
    const tick = () => {
      if (!enabledRef.current) return;
      if (typeof document !== "undefined" && document.visibilityState !== "visible") return;
      if (Date.now() - lastAtRef.current < POLL_MS - 1000) return;
      void refresh();
    };
    const timer = window.setInterval(tick, POLL_MS);
    document.addEventListener("visibilitychange", tick);
    return () => {
      aliveRef.current = false;
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", tick);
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
