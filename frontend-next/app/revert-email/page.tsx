"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { accountErrorKey } from "@/components/settings/account-self-service";
import { useT } from "@/lib/i18n";
import { revertEmailChange } from "@/lib/api/account";
import { userErrorMessage } from "@/lib/user-error";

/* The link mailed to the old address after an email change (?token=): one
 * click moves the account back there and signs every session out. A click,
 * not on open: mail scanners open links too. */
function RevertEmailCard() {
  const { t } = useT();
  const token = useSearchParams().get("token") ?? "";
  const [state, setState] = useState<"form" | "busy" | "done">("form");
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(token ? null : t("auth.verifyMissingToken"));

  const submit = async () => {
    setState("busy");
    setError(null);
    try {
      const r = await revertEmailChange(token);
      setEmail(r.email ?? "");
      setState("done");
    } catch (err) {
      const key = accountErrorKey(err);
      setError(key ? t(key) : userErrorMessage(err, t, "acctSelf.revertFailed"));
      setState("form");
    }
  };

  return (
    <AuthShell mode="login">
      <AuthCard kicker={t("acctSelf.confirmKicker")} title={state === "done" ? t("acctSelf.revertDoneTitle") : t("acctSelf.revertTitle")}>
        {state === "done" ? (
          <p role="status" className="body text-ink">
            {t("acctSelf.revertDone", { email })}
          </p>
        ) : (
          token && (
            <>
              <p className="caption mb-3 text-muted">{t("acctSelf.revertHint")}</p>
              <button type="button" className="btn btn-primary h-11 w-full" disabled={state === "busy"} onClick={() => void submit()}>
                {state === "busy" ? t("common.loading") : t("acctSelf.revertSubmit")}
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
          <Link href="/forgot-password">{t("acctSelf.revertResetPassword")}</Link>
          <Link href="/login">{t("auth.goToLogin")}</Link>
        </div>
      </AuthCard>
    </AuthShell>
  );
}

export default function RevertEmail() {
  return (
    <Suspense>
      <RevertEmailCard />
    </Suspense>
  );
}
