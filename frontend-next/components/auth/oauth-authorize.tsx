"use client";

import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useEffect, useMemo, useState } from "react";
import { AuthShell } from "@/components/auth/auth-shell";
import { AuthCard } from "@/components/auth/auth-card";
import { AuthProvider, useAuth } from "@/lib/auth";
import { useT } from "@/lib/i18n";
import { userErrorMessage } from "@/lib/user-error";
import { getMyUsage } from "@/lib/api/usage";
import { mcpPackageStatus } from "@/lib/mcp-connect";
import { authorizeStep } from "@/lib/api/mcp-connections";
import {
  authorizeRequestFrom,
  nextStep,
  isNavigableRedirect,
  originalQuery,
  resumePathFor,
  type AuthorizeCall,
  type AuthorizeOutcome,
} from "@/lib/oauth-authorize";

/* Consent page of MCP sign-in (OAuth 2.1 authorization endpoint). An MCP
 * client (Claude, ChatGPT, Claude Code, ...) opens it with an authorization
 * request; the signed-in person sees who is asking, where the browser will
 * go back to, and what is granted, then allows or refuses. Allowing gives
 * the client a code it exchanges for tokens that act as the person on /mcp
 * exactly like a personal token: read-only, bound to the current
 * organization, charged to the person's package.
 *
 * The backend validates the request before anything is shown; an unknown
 * client or a redirect URI it never registered is shown here and never
 * redirected to. The page uses the auth shell of the Word sign-in. */

type Phase = "loading" | "ask" | "leaving" | "back" | "error";

function OAuthAuthorize() {
  const { t } = useT();
  const router = useRouter();
  const params = useSearchParams();
  const auth = useAuth();
  const query = useMemo(() => originalQuery(new URLSearchParams(params.toString())), [params]);
  const request = useMemo(() => authorizeRequestFrom(query), [query]);
  const [phase, setPhase] = useState<Phase>("loading");
  const [outcome, setOutcome] = useState<AuthorizeOutcome | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [multiplier, setMultiplier] = useState<number | null>(null);
  const [back, setBack] = useState<{ to: string; host: string } | null>(null);

  const resumePath = resumePathFor(query.toString());

  // Navigates by itself only after the person clicked allow or refuse.
  const follow = (o: AuthorizeOutcome, call: AuthorizeCall) => {
    const step = nextStep(o, call);
    if (step.kind === "redirect") {
      setPhase("leaving");
      window.location.assign(step.to);
    } else if (step.kind === "back") {
      setBack({ to: step.to, host: step.host });
      setError(step.message ? t("oauthLogin.invalidWith", { error: step.message }) : t("oauthLogin.invalid"));
      setPhase("back");
    } else if (step.kind === "ask") {
      setOutcome(o);
      setPhase("ask");
    } else {
      setError(step.message ? t("oauthLogin.invalidWith", { error: step.message }) : t("oauthLogin.invalid"));
      setPhase("error");
    }
  };

  useEffect(() => {
    if (!auth.ready) return;
    if (!auth.isLoggedIn) {
      router.replace(`/login?next=${encodeURIComponent(resumePath)}`);
      return;
    }
    let cancelled = false;
    setPhase("loading");
    authorizeStep("validate", request)
      .then((o) => !cancelled && follow(o, "validate"))
      .catch((e) => {
        if (cancelled) return;
        setError(userErrorMessage(e, t, "oauthLogin.invalid"));
        setPhase("error");
      });
    getMyUsage()
      .then((r) => !cancelled && setMultiplier(mcpPackageStatus(r.data).multiplier))
      .catch(() => !cancelled && setMultiplier(mcpPackageStatus(null).multiplier));
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [auth.ready, auth.isLoggedIn, request]);

  const answer = async (allow: boolean) => {
    if (busy) return;
    setBusy(true);
    setError("");
    try {
      const call = allow ? "approve" : "deny";
      follow(await authorizeStep(call, request), call);
    } catch (e) {
      setError(t("oauthLogin.failed", { error: userErrorMessage(e, t, "err.generic") }));
    } finally {
      setBusy(false);
    }
  };

  const switchAccount = async () => {
    await auth.logout();
    router.replace(`/login?next=${encodeURIComponent(resumePath)}`);
  };

  const a = outcome?.authorization;
  const org = outcome?.organization ?? null;
  const name = auth.user?.username || auth.user?.email || "";

  return (
    <AuthShell mode="oauth" showcase={false}>
      <AuthCard kicker={t("oauthLogin.eyebrow")} title={t("oauthLogin.title")}>
        {phase === "loading" && <p className="body-sm animate-pulse text-muted">{t("workspace.loading")}</p>}

        {phase === "ask" && a && (
          <div className="flex flex-col gap-4">
            <p className="body-sm">
              {t("oauthLogin.prompt", { client: a.client_name, name })}
            </p>
            {a.client_id_host && (
              <p className="caption text-muted">{t("oauthLogin.publishedBy", { host: a.client_id_host })}</p>
            )}

            <div className="rounded-lg border border-hairline bg-surface-strong px-3 py-3">
              <p className="caption text-muted">{t("oauthLogin.returnsTo")}</p>
              <p className="break-all font-mono text-lg font-semibold text-ink">{a.redirect_host}</p>
              {!/^https?:\/\//i.test(a.redirect_uri) && (
                <p className="caption mt-1 text-muted">{t("oauthLogin.appScheme")}</p>
              )}
              {a.localhost_redirect && (
                <p className="caption mt-1 text-warning">{t("oauthLogin.localhostWarning")}</p>
              )}
            </div>

            <div className="flex flex-col gap-1">
              <p className="caption font-semibold text-ink">{t("oauthLogin.grantsTitle")}</p>
              <ul className="body-sm list-disc space-y-1 pl-5">
                <li>{t("oauthLogin.grantRead")}</li>
                <li>{t("oauthLogin.grantNoChange")}</li>
                <li>{t("oauthLogin.grantCharge", { n: multiplier ?? "…" })}</li>
                <li>
                  {org
                    ? t("oauthLogin.grantOrg", { org: org.name || String(org.id) })
                    : t("oauthLogin.grantNoOrg")}
                </li>
              </ul>
            </div>

            <p className="caption text-muted">{t("oauthLogin.revokeHint")}</p>
            {error && <p className="caption text-error">{error}</p>}
            <div className="flex flex-col gap-2 sm:flex-row">
              <button className="btn btn-primary h-11 flex-1" disabled={busy} onClick={() => void answer(true)}>
                {t("oauthLogin.allow")}
              </button>
              <button className="btn btn-outline h-11" disabled={busy} onClick={() => void answer(false)}>
                {t("oauthLogin.refuse")}
              </button>
            </div>
            <button className="caption self-center text-muted underline" onClick={() => void switchAccount()}>
              {t("wordLogin.switchAccount")}
            </button>
          </div>
        )}

        {phase === "leaving" && <p className="body-sm">{t("oauthLogin.leaving")}</p>}

        {phase === "back" && back && (
          <div className="flex flex-col gap-3">
            <p className="body-sm text-error">{error}</p>
            <p className="caption text-muted">{t("oauthLogin.backHint", { host: back.host })}</p>
            <button
              className="btn btn-outline h-11"
              onClick={() => {
                if (isNavigableRedirect(back.to)) window.location.assign(back.to);
              }}
            >
              {t("oauthLogin.backToApp")}
            </button>
          </div>
        )}

        {phase === "error" && (
          <div className="flex flex-col gap-3">
            <p className="body-sm text-error">{error || t("oauthLogin.invalid")}</p>
            <p className="caption text-muted">{t("oauthLogin.invalidHint")}</p>
          </div>
        )}
      </AuthCard>
    </AuthShell>
  );
}

export function OAuthAuthorizePage() {
  return (
    <AuthProvider>
      <Suspense>
        <OAuthAuthorize />
      </Suspense>
    </AuthProvider>
  );
}
