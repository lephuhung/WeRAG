"use client";

import Link from "next/link";
import { useSearchParams } from "next/navigation";
import { Suspense, useEffect, useRef, useState } from "react";
import { AuthShell, authStyles as styles } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { useT } from "@/lib/i18n";
import { verifyEmailToken } from "@/lib/api/auth";
import { registerErrorKey, userErrorMessage } from "@/lib/user-error";

/* The activation link of the sign-up mail (?token=): confirmed on open.
 * The token is single-use, so the call runs once even under Strict Mode. */
function VerifyEmailCard() {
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
    verifyEmailToken(token)
      .then((r) => {
        setEmail(r.email ?? "");
        setState("done");
      })
      .catch((err) => {
        const key = registerErrorKey(err);
        setError(key ? t(key) : userErrorMessage(err, t, "auth.verifyFailedTitle"));
        setState("failed");
      });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [token]);

  return (
    <AuthShell mode="register">
      <AuthCard
        kicker={t("auth.verifyKicker")}
        title={state === "done" ? t("auth.verifyDoneTitle") : state === "failed" ? t("auth.verifyFailedTitle") : t("auth.verifyTitle")}
      >
        {state === "done" && (
          <p role="status" className="body text-ink">
            {t("auth.verifyDone", { email })}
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

export default function VerifyEmail() {
  return (
    <Suspense>
      <VerifyEmailCard />
    </Suspense>
  );
}
