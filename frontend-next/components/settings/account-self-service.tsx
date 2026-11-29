/* Self-service rights over one's own account, shown under the profile
 * section: change the sign-in email (link mailed to the new address),
 * download a copy of one's data, and delete the account (danger zone).
 * Kept out of profile-settings.tsx, which the Word add-in shares. */
"use client";

import { useEffect, useState } from "react";
import { useAuth } from "@/lib/auth";
import { useT, type LocaleKey } from "@/lib/i18n";
import { ApiError, clearTokens } from "@/lib/api-client";
import { getCurrentUser, getTwoFactorStatus } from "@/lib/api/auth";
import {
  accountDeletionRefusal,
  apiErrorText,
  deleteMyAccount,
  exportMyData,
  previewMyAccountDeletion,
  requestEmailChange,
  type AccountDeletionPreview,
} from "@/lib/api/account";
import { Modal } from "@/components/modal";
import { FieldLabel } from "@/components/settings/field";
import { Notice } from "@/components/settings/notice";
import { useToast } from "@/components/toast";
import { userErrorMessage } from "@/lib/user-error";
import { formatDateTime } from "@/lib/datetime";

/* Backend messages (English sentinels) → UI strings. */
export function accountErrorKey(e: unknown): LocaleKey | null {
  const m = apiErrorText(e).toLowerCase();
  if (m.includes("too many wrong")) return "acctSelf.err.tooManyAttempts";
  if (m.includes("already used by another account")) return "acctSelf.err.emailTaken";
  if (m.includes("same as the current")) return "acctSelf.err.emailSame";
  if (m.includes("not valid")) return "acctSelf.err.emailInvalid";
  if (m.includes("no password yet")) return "acctSelf.err.noPassword";
  if (m.includes("password is incorrect")) return "acctSelf.err.password";
  if (m.includes("two-factor")) return "acctSelf.err.totp";
  if (m.includes("moment ago")) return "acctSelf.err.tooSoon";
  if (m.includes("already been used") || m.includes("link is invalid")) return "auth.linkInvalid";
  if (m.includes("link has expired")) return "auth.linkExpired";
  if (m.includes("email is not configured") || m.includes("frontend_base_url")) return "auth.emailNotConfigured";
  return null;
}

/* Whether the signed-in account has a password it knows (an OIDC account
 * gets a random one until the person sets theirs). */
function useHasPassword(): boolean {
  const [has, setHas] = useState(true);
  useEffect(() => {
    let alive = true;
    getCurrentUser()
      .then((r) => alive && setHas(r.data?.user?.preferences?.oidc_only_login !== true))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, []);
  return has;
}

/* Two-factor sign-in state, read once per open form. */
function useTwoFactor(active: boolean): boolean {
  const [on, setOn] = useState(false);
  useEffect(() => {
    if (!active) return;
    let alive = true;
    getTwoFactorStatus()
      .then((s) => alive && setOn(!!s.enabled))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [active]);
  return on;
}

function ChangeEmail() {
  const { t, locale } = useT();
  const auth = useAuth();
  const hasPassword = useHasPassword();
  const [open, setOpen] = useState(false);
  const twoFactor = useTwoFactor(open);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [sentTo, setSentTo] = useState("");

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const res = await requestEmailChange(email.trim(), password, twoFactor ? code : undefined);
      setSentTo(res.pending_email ?? email.trim());
      setOpen(false);
      setPassword("");
      setCode("");
    } catch (e) {
      const refusal = accountDeletionRefusal(e);
      const until = (e instanceof ApiError
        ? ((e.payload as { error?: { details?: { until?: unknown } } } | undefined)?.error?.details?.until)
        : undefined) as string | undefined;
      if (refusal?.reason === "revert_pending") setError(t("acctSelf.err.revertPending", { time: formatDateTime(until ?? "", locale) }));
      else {
        const key = accountErrorKey(e);
        setError(key ? t(key) : userErrorMessage(e, t, "common.error"));
      }
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      <h3 className="body-md mb-2 font-semibold text-ink">{t("acctSelf.emailTitle")}</h3>
      <div className="flex flex-wrap items-center gap-2">
        <span className="body text-ink">{auth.user?.email}</span>
        {hasPassword && !open && (
          <button type="button" className="btn btn-outline btn-sm" onClick={() => { setOpen(true); setSentTo(""); setError(""); }}>
            {t("acctSelf.changeEmail")}
          </button>
        )}
      </div>
      {!hasPassword && <p className="caption mt-1 text-muted">{t("acctSelf.emailNoPassword")}</p>}
      {sentTo && (
        <Notice tone="info" className="mt-2">
          {t("acctSelf.emailLinkSent", { email: sentTo })}
        </Notice>
      )}
      {open && (
        <form
          className="mt-3 flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            void submit();
          }}
        >
          <div>
            <FieldLabel htmlFor="acct-new-email">{t("acctSelf.newEmail")}</FieldLabel>
            <input id="acct-new-email" className="input" type="email" autoComplete="email" required
              value={email} onChange={(e) => setEmail(e.target.value)} />
          </div>
          <div>
            <FieldLabel htmlFor="acct-email-password">{t("acctSelf.currentPassword")}</FieldLabel>
            <input id="acct-email-password" className="input" type="password" autoComplete="current-password" required
              value={password} onChange={(e) => setPassword(e.target.value)} />
          </div>
          {twoFactor && (
            <div>
              <FieldLabel htmlFor="acct-email-code">{t("acctSelf.totpCode")}</FieldLabel>
              <input id="acct-email-code" className="input" inputMode="numeric" autoComplete="one-time-code"
                value={code} onChange={(e) => setCode(e.target.value)} />
            </div>
          )}
          {error && <Notice tone="error">{error}</Notice>}
          <div className="flex gap-2">
            <button type="submit" className="btn btn-primary btn-sm"
              disabled={busy || !email.trim() || !password || (twoFactor && !code.trim())}>
              {busy ? t("common.loading") : t("acctSelf.sendLink")}
            </button>
            <button type="button" className="btn btn-outline btn-sm" onClick={() => setOpen(false)} disabled={busy}>
              {t("common.cancel")}
            </button>
          </div>
        </form>
      )}
    </div>
  );
}

function ExportData() {
  const { t } = useT();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const download = async () => {
    setBusy(true);
    try {
      const { blob, fileName } = await exportMyData();
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = fileName || "werag-du-lieu-cua-toi.zip";
      document.body.appendChild(a);
      a.click();
      a.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
    } catch (e) {
      if (e instanceof ApiError && e.status === 429) toast.error(t("acctSelf.exportTooSoon"));
      else toast.error(userErrorMessage(e, t, "common.error"));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div>
      <h3 className="body-md mb-1 font-semibold text-ink">{t("acctSelf.exportTitle")}</h3>
      <p className="caption mb-2 text-muted">{t("acctSelf.exportHint")}</p>
      <button type="button" className="btn btn-outline btn-sm" disabled={busy} onClick={() => void download()}>
        {busy ? t("acctSelf.exportBusy") : t("acctSelf.exportCta")}
      </button>
    </div>
  );
}

/* The refusal of a deletion (backend error.details.reason) as a sentence. */
function refusalText(e: unknown, t: (k: LocaleKey, v?: Record<string, string | number>) => string): string | null {
  const refusal = accountDeletionRefusal(e);
  if (refusal?.reason === "sole_owner") return t("acctSelf.err.soleOwner", { tenant: refusal.tenantName ?? "" });
  if (refusal?.reason === "sole_admin") return t("acctSelf.err.soleAdmin", { tenant: refusal.tenantName ?? "" });
  if (refusal?.reason === "system_admin") return t("acctSelf.err.systemAdmin");
  if (refusal?.reason === "refund_open")
    return refusal.tenantName ? t("acctSelf.err.refundOpenOrg", { tenant: refusal.tenantName }) : t("acctSelf.err.refundOpen");
  return null;
}

/* What the deletion does with the organizations the person runs alone. */
function SoloTenants({ preview }: { preview: AccountDeletionPreview }) {
  const { t } = useT();
  if (!preview.tenants.length) return null;
  return (
    <div className="flex flex-col gap-2">
      {preview.tenants.map((tn) => {
        const del = tn.delete_kbs ?? [];
        const keep = tn.keep_kbs ?? [];
        return (
          <div key={tn.id} className="rounded-md border border-hairline p-3">
            <div className="body text-ink">{t("acctSelf.soloTenant", { name: tn.name })}</div>
            {del.length > 0 && (
              <p className="caption mt-1 text-muted">
                {t("acctSelf.soloDeleteKBs", { names: del.map((k) => k.name).join(", ") })}
              </p>
            )}
            {keep.length > 0 ? (
              <p className="caption mt-1 text-warning">
                {t("acctSelf.soloKeepKBs", { names: keep.map((k) => k.name).join(", ") })}
              </p>
            ) : (
              <p className="caption mt-1 text-muted">{t("acctSelf.soloTenantDeleted")}</p>
            )}
          </div>
        );
      })}
    </div>
  );
}

function DeleteAccount() {
  const { t } = useT();
  const auth = useAuth();
  const [open, setOpen] = useState(false);
  const [preview, setPreview] = useState<AccountDeletionPreview | null>(null);
  const [blocked, setBlocked] = useState("");
  const [typed, setTyped] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [mailedTo, setMailedTo] = useState("");
  const expected = auth.user?.email || auth.user?.username || "";
  const hasPassword = preview ? preview.has_password : true;
  const twoFactor = !!preview?.two_factor;

  useEffect(() => {
    if (!open) return;
    let alive = true;
    setPreview(null);
    setBlocked("");
    previewMyAccountDeletion()
      .then((r) => alive && setPreview(r.data))
      .catch((e) => {
        if (!alive) return;
        setBlocked(refusalText(e, t) ?? userErrorMessage(e, t, "common.error"));
      });
    return () => {
      alive = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  const confirmed =
    typed.trim().toLowerCase() === expected.toLowerCase() ||
    (!!auth.user?.username && typed.trim() === auth.user.username);
  const ready = !!preview && !blocked && confirmed && (!hasPassword || (!!password && (!twoFactor || !!code.trim())));

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const res = await deleteMyAccount(hasPassword ? password : "", twoFactor ? code : undefined);
      if (res.mail_sent) {
        setMailedTo(res.email ?? auth.user?.email ?? "");
        setBusy(false);
        return;
      }
      clearTokens();
      window.location.href = "/login";
    } catch (e) {
      const refusal = refusalText(e, t);
      if (refusal) setError(refusal);
      else {
        const key = accountErrorKey(e);
        setError(key ? t(key) : userErrorMessage(e, t, "common.error"));
      }
      setBusy(false);
    }
  };

  return (
    <div className="rounded-lg border border-error/40 p-4">
      <h3 className="body-md mb-1 font-semibold text-error">{t("acctSelf.dangerTitle")}</h3>
      <p className="caption mb-3 text-muted">{t("acctSelf.dangerHint")}</p>
      <button type="button" className="btn btn-danger btn-sm" onClick={() => { setOpen(true); setError(""); setMailedTo(""); }}>
        {t("acctSelf.deleteCta")}
      </button>
      <Modal open={open} title={t("acctSelf.deleteConfirmTitle")} onClose={() => !busy && setOpen(false)} width="w-[520px]">
        <form
          className="flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (ready) void submit();
          }}
        >
          <p className="body text-ink">{t("acctSelf.deleteWhatGoes")}</p>
          <p className="caption text-muted">{t("acctSelf.deleteWhatStays")}</p>
          {blocked && <Notice tone="error">{blocked}</Notice>}
          {!preview && !blocked && <p className="caption text-muted">{t("common.loading")}</p>}
          {preview && <SoloTenants preview={preview} />}
          {mailedTo ? (
            <Notice tone="info">{t("acctSelf.deleteMailSent", { email: mailedTo })}</Notice>
          ) : (
            preview && !blocked && (
              <>
                <div>
                  <FieldLabel htmlFor="acct-del-confirm">{t("acctSelf.deleteTypeToConfirm", { value: expected })}</FieldLabel>
                  <input id="acct-del-confirm" className="input" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
                </div>
                {hasPassword ? (
                  <>
                    <div>
                      <FieldLabel htmlFor="acct-del-password">{t("acctSelf.currentPassword")}</FieldLabel>
                      <input id="acct-del-password" className="input" type="password" autoComplete="current-password"
                        value={password} onChange={(e) => setPassword(e.target.value)} />
                    </div>
                    {twoFactor && (
                      <div>
                        <FieldLabel htmlFor="acct-del-code">{t("acctSelf.totpCode")}</FieldLabel>
                        <input id="acct-del-code" className="input" inputMode="numeric" autoComplete="one-time-code"
                          value={code} onChange={(e) => setCode(e.target.value)} />
                      </div>
                    )}
                  </>
                ) : (
                  <p className="caption text-muted">{t("acctSelf.deleteByMail")}</p>
                )}
              </>
            )
          )}
          {error && <Notice tone="error">{error}</Notice>}
          <div className="flex justify-end gap-2">
            <button type="button" className="btn btn-outline btn-sm" onClick={() => setOpen(false)} disabled={busy}>
              {mailedTo ? t("common.close") : t("common.cancel")}
            </button>
            {!mailedTo && (
              <button type="submit" className="btn btn-danger btn-sm" disabled={busy || !ready}>
                {busy ? t("acctSelf.deleting") : hasPassword ? t("acctSelf.deleteSubmit") : t("acctSelf.deleteSendLink")}
              </button>
            )}
          </div>
        </form>
      </Modal>
    </div>
  );
}

export function AccountSelfService() {
  return (
    <div className="flex flex-col gap-6 border-t border-hairline pt-5">
      <ChangeEmail />
      <ExportData />
      <DeleteAccount />
    </div>
  );
}
