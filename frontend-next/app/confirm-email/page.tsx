"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useEffect, useRef, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { useT } from "@/lib/i18n";
import { clearTokens } from "@/lib/api-client";
import { apiErrorText, confirmEmailChange } from "@/lib/api/account";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";

/* The link of the change-email mail (?token=), sent to the new address:
 * opening it moves the account there. Every session of the account is
 * revoked, so this browser signs in again with the new address. The token
 * is single-use, so the call runs once even under Strict Mode. */
function ConfirmEmailCard() {
  const { t } = useT();
  const searchParams = useSearchParams();
  const token = searchParams.get("token") ?? "";
  const [state, setState] = useState<"busy" | "done" | "failed">(token ? "busy" : "failed");
  const [email, setEmail] = useState("");
  const [error, setError] = useState<string | null>(token ? null : t("auth.verifyMissingToken"));
  const started = useRef(false);

  useEffect(() => {
    if (!token || started.current) return;
    started.current = true;
    confirmEmailChange(token)
      .then((r) => {
        setEmail(r.email ?? "");
        clearTokens();
        setState("done");
      })
      .catch((err) => {
        if (apiErrorText(err).toLowerCase().includes("already used by another account")) {
          setError(t("acctSelf.err.emailTaken"));
        } else {
          const key = registerErrorKey(err);
          setError(key ? t(key) : userErrorMessage(err, t, "acctSelf.confirmFailedTitle"));
        }
        setState("failed");
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token]);

  return (
    <AuthShell mode="login">
      <AuthCard
        kicker={t("acctSelf.confirmKicker")}
        title={
          state === "done"
            ? t("acctSelf.confirmDoneTitle")
            : state === "failed"
              ? t("acctSelf.confirmFailedTitle")
              : t("acctSelf.confirmTitle")
        }
      >
        {state === "done" && (
          <p role="status" className="body text-ink">
            {t("acctSelf.confirmDone", { email })}
          </p>
        )}
        {state === "failed" && error && (
          <p role="alert" className={styles.error}>
            {error}
          </p>
        )}
        {state !== "busy" && (
          <div className={styles.links}>
            <Link href="/login">{t("auth.goToLogin")}</Link>
          </div>
        )}
      </AuthCard>
    </AuthShell>
  );
}

export default function ConfirmEmail() {
  return (
    <Suspense>
      <ConfirmEmailCard />
    </Suspense>
  );
}
