/* "Phiên đăng nhập": the devices signed in to the account (GET
 * /auth/sessions), the current one first, each with its device, IP and last
 * activity; any other can be signed out, or all of them at once. Signing
 * out the current row ends this session (back to the sign-in page). */
"use client";

import { useCallback, useEffect, useState } from "react";
import { clearTokens, signInPath } from "@/lib/api-client";
import { listSessions, revokeOtherSessions, revokeSession, type AuthSession } from "@/lib/api/auth";
import { formatDateTime } from "@/lib/datetime";
import { useT } from "@/lib/i18n";
import { deviceParts } from "@/lib/user-agent";
import { userErrorMessage } from "@/lib/user-error";
import { Notice } from "@/components/settings/notice";
import { useToast } from "@/components/toast";

export function SessionsSettings() {
  const { t, locale } = useT();
  const toast = useToast();
  const [sessions, setSessions] = useState<AuthSession[] | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState<string | null>(null);

  const load = useCallback(async () => {
    try {
      setSessions(await listSessions());
      setError(null);
    } catch (e) {
      setError(userErrorMessage(e, t, "sessions.loadFailed"));
    }
  }, [t]);

  useEffect(() => {
    void load();
  }, [load]);

  const label = (s: AuthSession) => {
    const { browser, os } = deviceParts(s.user_agent);
    if (browser && os) return t("sessions.deviceOn", { browser, os });
    return browser || os || t("sessions.unknownDevice");
  };

  const signOut = async (s: AuthSession) => {
    setBusy(s.id);
    try {
      await revokeSession(s.id);
      if (s.current) {
        clearTokens();
        window.location.href = signInPath();
        return;
      }
      toast.success(t("sessions.signedOut"));
      await load();
    } catch (e) {
      toast.error(userErrorMessage(e, t, "sessions.revokeFailed"));
    } finally {
      setBusy(null);
    }
  };

  const signOutOthers = async () => {
    setBusy("others");
    try {
      await revokeOtherSessions();
      toast.success(t("sessions.othersSignedOut"));
      await load();
    } catch (e) {
      toast.error(userErrorMessage(e, t, "sessions.revokeFailed"));
    } finally {
      setBusy(null);
    }
  };

  const others = (sessions ?? []).filter((s) => !s.current).length;

  return (
    <div>
      <h3 className="title-sm mb-3">{t("sessions.title")}</h3>
      <p className="caption mb-3 text-muted">{t("sessions.hint")}</p>
      {error && (
        <div className="mb-3">
          <Notice tone="error">{error}</Notice>
        </div>
      )}
      {sessions === null && !error && <p className="caption text-muted">{t("common.loading")}</p>}
      {sessions !== null && (
        <ul className="flex flex-col divide-y divide-hairline rounded-md border border-hairline">
          {sessions.map((s) => (
            <li key={s.id} className="flex flex-wrap items-center gap-3 px-3 py-2.5">
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="body-sm font-medium">{label(s)}</span>
                  {s.current && <span className="badge-pill bg-surface-strong text-muted">{t("sessions.current")}</span>}
                </div>
                <div className="caption text-muted">
                  {[s.ip_address ? t("sessions.ip", { ip: s.ip_address }) : "", t("sessions.lastActive", { time: formatDateTime(s.last_active_at, locale) })]
                    .filter(Boolean)
                    .join(" · ")}
                </div>
              </div>
              <button
                type="button"
                className="btn btn-sm"
                disabled={busy !== null}
                onClick={() => void signOut(s)}
              >
                {busy === s.id ? t("common.loading") : t("sessions.signOut")}
              </button>
            </li>
          ))}
        </ul>
      )}
      {sessions !== null && (
        <div className="mt-3 flex items-center gap-3">
          {others > 0 ? (
            <button type="button" className="btn btn-sm" disabled={busy !== null} onClick={() => void signOutOthers()}>
              {busy === "others" ? t("common.loading") : t("sessions.signOutOthers")}
            </button>
          ) : (
            <span className="caption text-muted">{t("sessions.noOthers")}</span>
          )}
        </div>
      )}
    </div>
  );
}
