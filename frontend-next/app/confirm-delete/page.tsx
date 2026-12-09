"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { accountErrorKey } from "@/components/settings/account-self-service";
import { useT } from "@/lib/i18n";
import { clearTokens, getTokens } from "@/lib/api-client";
import { accountDeletionRefusal, confirmAccountDeletion, signedInUserId } from "@/lib/api/account";
import { userErrorMessage } from "@/lib/user-error";

/* The deletion link mailed to an account without password (OIDC): the
 * account is deleted after one more click on this page. */
function ConfirmDeleteCard() {
  const { t } = useT();
  const token = useSearchParams().get("token") ?? "";
  const [state, setState] = useState<"form" | "busy" | "done">("form");
  const [error, setError] = useState<string | null>(token ? null : t("auth.verifyMissingToken"));

  const submit = async () => {
    setState("busy");
    setError(null);
    const before = signedInUserId(getTokens().token);
    try {
      const r = await confirmAccountDeletion(token);
      if (before && before === r.data?.user_id) clearTokens();
      setState("done");
    } catch (err) {
      const refusal = accountDeletionRefusal(err);
      if (refusal?.reason === "sole_owner") setError(t("acctSelf.err.soleOwner", { tenant: refusal.tenantName ?? "" }));
      else if (refusal?.reason === "sole_admin") setError(t("acctSelf.err.soleAdmin", { tenant: refusal.tenantName ?? "" }));
      else if (refusal?.reason === "system_admin") setError(t("acctSelf.err.systemAdmin"));
      else if (refusal?.reason === "refund_open")
        setError(refusal.tenantName ? t("acctSelf.err.refundOpenOrg", { tenant: refusal.tenantName }) : t("acctSelf.err.refundOpen"));
      else {
        const key = accountErrorKey(err);
        setError(key ? t(key) : userErrorMessage(err, t, "common.error"));
      }
      setState("form");
    }
  };

  return (
    <AuthShell mode="login">
      <AuthCard kicker={t("acctSelf.dangerTitle")} title={state === "done" ? t("acctSelf.deletedTitle") : t("acctSelf.deleteConfirmTitle")}>
        {state === "done" ? (
          <p role="status" className="body text-ink">{t("acctSelf.deleted")}</p>
        ) : (
          token && (
            <>
              <p className="caption mb-2 text-muted">{t("acctSelf.deleteWhatGoes")}</p>
              <p className="caption mb-3 text-muted">{t("acctSelf.deleteWhatStays")}</p>
              <button type="button" className="btn btn-danger h-11 w-full" disabled={state === "busy"} onClick={() => void submit()}>
                {state === "busy" ? t("acctSelf.deleting") : t("acctSelf.deleteSubmit")}
              </button>
            </>
          )
        )}
        {error && (
          <p role="alert" className={styles.error}>
            {error}
          </p>
        )}
        <div className={styles.links}>
          <Link href="/login">{t("auth.goToLogin")}</Link>
        </div>
      </AuthCard>
    </AuthShell>
  );
}

export default function ConfirmDelete() {
  return (
    <Suspense>
      <ConfirmDeleteCard />
    </Suspense>
  );
}
