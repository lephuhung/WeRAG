/* Self-service rights over one's own account, shown under the profile
 * section: change the sign-in email (link mailed to the new address),
 * download a copy of one's data, and delete the account (danger zone).
 * Kept out of profile-settings.tsx, which the Word add-in shares. */
"use client";

import { useEffect, useState } from "react";
import { useAuth } from "@/lib/auth";
import { useT, type LocaleKey } from "@/lib/i18n";
import { ApiError, clearTokens } from "@/lib/api-client";
import { getTwoFactorStatus } from "@/lib/api/auth";
import {
  accountDeletionRefusal,
  apiErrorText,
  deleteMyAccount,
  exportMyData,
  requestEmailChange,
} from "@/lib/api/account";
import { Modal } from "@/components/modal";
import { FieldLabel } from "@/components/settings/field";
import { Notice } from "@/components/settings/notice";
import { useToast } from "@/components/toast";
import { userErrorMessage } from "@/lib/user-error";

/* Backend messages (English sentinels) → UI strings. */
function accountErrorKey(e: unknown): LocaleKey | null {
  const m = apiErrorText(e).toLowerCase();
  if (m.includes("already used by another account")) return "acctSelf.err.emailTaken";
  if (m.includes("same as the current")) return "acctSelf.err.emailSame";
  if (m.includes("not valid")) return "acctSelf.err.emailInvalid";
  if (m.includes("no password yet")) return "acctSelf.err.noPassword";
  if (m.includes("password is incorrect")) return "acctSelf.err.password";
  if (m.includes("two-factor")) return "acctSelf.err.totp";
  if (m.includes("moment ago")) return "acctSelf.err.tooSoon";
  if (m.includes("email is not configured") || m.includes("frontend_base_url")) return "auth.emailNotConfigured";
  return null;
}

function ChangeEmail() {
  const { t } = useT();
  const auth = useAuth();
  const [open, setOpen] = useState(false);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [sentTo, setSentTo] = useState("");

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      const res = await requestEmailChange(email.trim(), password);
      setSentTo(res.pending_email ?? email.trim());
      setOpen(false);
      setPassword("");
    } catch (e) {
      const key = accountErrorKey(e);
      setError(key ? t(key) : userErrorMessage(e, t, "common.error"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div>
      <h3 className="body-md mb-2 font-semibold text-ink">{t("acctSelf.emailTitle")}</h3>
      <div className="flex flex-wrap items-center gap-2">
        <span className="body text-ink">{auth.user?.email}</span>
        {!open && (
          <button type="button" className="btn btn-outline btn-sm" onClick={() => { setOpen(true); setSentTo(""); setError(""); }}>
            {t("acctSelf.changeEmail")}
          </button>
        )}
      </div>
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
          {error && <Notice tone="error">{error}</Notice>}
          <div className="flex gap-2">
            <button type="submit" className="btn btn-primary btn-sm" disabled={busy || !email.trim() || !password}>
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

function DeleteAccount() {
  const { t } = useT();
  const auth = useAuth();
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [password, setPassword] = useState("");
  const [code, setCode] = useState("");
  const [twoFactor, setTwoFactor] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const expected = auth.user?.email || auth.user?.username || "";

  useEffect(() => {
    if (!open) return;
    let alive = true;
    getTwoFactorStatus()
      .then((s) => alive && setTwoFactor(!!s.enabled))
      .catch(() => {});
    return () => {
      alive = false;
    };
  }, [open]);

  const confirmed =
    typed.trim().toLowerCase() === expected.toLowerCase() ||
    (!!auth.user?.username && typed.trim() === auth.user.username);

  const submit = async () => {
    setBusy(true);
    setError("");
    try {
      await deleteMyAccount(password, twoFactor ? code : undefined);
      clearTokens();
      window.location.href = "/login";
    } catch (e) {
      const refusal = accountDeletionRefusal(e);
      if (refusal?.reason === "sole_admin") setError(t("acctSelf.err.soleAdmin", { tenant: refusal.tenantName ?? "" }));
      else if (refusal?.reason === "system_admin") setError(t("acctSelf.err.systemAdmin"));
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
      <button type="button" className="btn btn-danger btn-sm" onClick={() => { setOpen(true); setError(""); }}>
        {t("acctSelf.deleteCta")}
      </button>
      <Modal open={open} title={t("acctSelf.deleteConfirmTitle")} onClose={() => !busy && setOpen(false)} width="w-[480px]">
        <form
          className="flex flex-col gap-3"
          onSubmit={(e) => {
            e.preventDefault();
            if (confirmed && password) void submit();
          }}
        >
          <p className="body text-ink">{t("acctSelf.dangerHint")}</p>
          <div>
            <FieldLabel htmlFor="acct-del-confirm">{t("acctSelf.deleteTypeToConfirm", { value: expected })}</FieldLabel>
            <input id="acct-del-confirm" className="input" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
          </div>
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
          {error && <Notice tone="error">{error}</Notice>}
          <div className="flex justify-end gap-2">
            <button type="button" className="btn btn-outline btn-sm" onClick={() => setOpen(false)} disabled={busy}>
              {t("common.cancel")}
            </button>
            <button type="submit" className="btn btn-danger btn-sm"
              disabled={busy || !confirmed || !password || (twoFactor && !code.trim())}>
              {busy ? t("acctSelf.deleting") : t("acctSelf.deleteSubmit")}
            </button>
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
