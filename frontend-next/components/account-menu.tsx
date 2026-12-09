/* Bottom-of-sidebar account button (replaces the old top-right header menu):
 * avatar + name + role, opening an upward popover with the pending-
 * abbreviations count (approvers only — so suggestions can't go unnoticed
 * inside deep settings), Settings (opens SettingsModal), the SystemAdmin
 * console link (system admins only), the EN/VI pill switch and Sign out. */
"use client";

import { usePathname, useRouter } from "next/navigation";
import { useCallback, useEffect, useRef, useState } from "react";
import { listAbbreviations } from "@/lib/api/abbreviations";
import { getMyPendingInvitationCount } from "@/lib/api/tenants";
import { INVITATIONS_CHANGED_EVENT, INVITATIONS_PATH } from "@/lib/invitations";
import { formatTokens, getMyUsage, type UsageSummary } from "@/lib/api/usage";
import { useAuth, useTenantRole } from "@/lib/auth";
import { useAvatarUrl } from "@/lib/avatar";
import { useT, type Locale } from "@/lib/i18n";
import { SETTINGS_REDIRECTED_EVENT, consumeSettingsRedirect } from "@/lib/settings-deep-link";
import { SettingsModal } from "@/components/settings-modal";
import { HELP_PATH, WordAddinInstallModal } from "@/components/help/word-addin-install-modal";
import { UsagePlanPill } from "@/components/usage-plan-pill";
import { quotaPeriod } from "@/lib/usage-meter";
import { ADMIN_PATH } from "@/components/admin/admin-routes";
import {
  IconBook,
  IconCheck,
  IconChevronRight,
  IconChevronUp,
  IconDownload,
  IconExternal,
  IconInfoCircle,
  IconLogout,
  IconPulse,
  IconSettings,
  IconUser,
} from "@/components/icons";

const LOCALES: { id: Locale; label: string }[] = [
  { id: "en", label: "EN" },
  { id: "vi", label: "VI" },
];

const PENDING_POLL_MS = 20_000;
/** How often the pending organization invitations are counted. */
const INVITES_POLL_MS = 60_000;

/* The rail's footer opens this upward and has room for the name; a top bar
 * (the administration console) opens it downward from the right edge and
 * only has room for the avatar. */
export function AccountMenu({
  placement = "up",
  compact = false,
}: {
  placement?: "up" | "down";
  compact?: boolean;
} = {}) {
  const router = useRouter();
  const pathname = usePathname();
  const { t, locale, setLocale } = useT();
  const auth = useAuth();
  const { role, isSystemAdmin, isGuest } = useTenantRole();
  const [open, setOpen] = useState(false);
  const [settingsOpen, setSettingsOpen] = useState(false);
  const [settingsSection, setSettingsSection] = useState("general");
  const [wordInstallOpen, setWordInstallOpen] = useState(false);
  const [pending, setPending] = useState(0);
  /* Organization invitations waiting for this person's answer. */
  const [invites, setInvites] = useState(0);
  const [usage, setUsage] = useState<UsageSummary | null>(null);
  const rootRef = useRef<HTMLDivElement>(null);

  /* The pending count behind the badge. New suggestions are announced by
   * the in-app notification (an abbreviation_pending digest in the bell),
   * so this only counts, it never toasts. */
  const refreshPending = useCallback(async () => {
    try {
      const res = await listAbbreviations({ isActive: false, page: 1, pageSize: 1 });
      setPending(res.total ?? 0);
    } catch {
      /* non-fatal — badge just stays stale */
    }
  }, []);

  /* Pending count: on mount, every 20s, on returning to the tab, and whenever the abbreviations
   * manager mutates (it dispatches weknora:abbreviations-changed). */
  useEffect(() => {
    if (!isSystemAdmin) return;
    void refreshPending();
    const timer = window.setInterval(() => void refreshPending(), PENDING_POLL_MS);
    const onChanged = () => void refreshPending();
    const onVisible = () => document.visibilityState === "visible" && void refreshPending();
    window.addEventListener("weknora:abbreviations-changed", onChanged);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener("weknora:abbreviations-changed", onChanged);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [isSystemAdmin, refreshPending]);

  /* Pending invitations: on mount, every minute, on returning to the tab
   * and after an answer on the invitations page. */
  useEffect(() => {
    if (!auth.isLoggedIn) return;
    const refresh = () =>
      void getMyPendingInvitationCount()
        .then((res) => setInvites(res.data?.pending_count ?? 0))
        .catch(() => {
          /* non-fatal — the entry just stays stale */
        });
    refresh();
    const timer = window.setInterval(refresh, INVITES_POLL_MS);
    const onVisible = () => document.visibilityState === "visible" && refresh();
    window.addEventListener(INVITATIONS_CHANGED_EVENT, refresh);
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      window.removeEventListener(INVITATIONS_CHANGED_EVENT, refresh);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [auth.isLoggedIn]);

  useEffect(() => setOpen(false), [pathname]);

  /* Legacy settings URLs redirect into the platform shell. Consume the
   * requested section after navigation so the modal opens reliably. */
  useEffect(() => {
    const section = consumeSettingsRedirect(window.sessionStorage);
    if (!section) return;
    setSettingsSection(section);
    setSettingsOpen(true);
    // a section already open reads the link's query now (one not mounted
    // yet reads it when it mounts)
    window.dispatchEvent(new CustomEvent(SETTINGS_REDIRECTED_EVENT, { detail: section }));
  }, [pathname]);

  /* Own usage counters, refreshed each time the menu opens: cheap (two
   * indexed rows) and always current for the person looking at it. */
  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    getMyUsage()
      .then((res) => {
        if (!cancelled) setUsage(res.data ?? null);
      })
      .catch(() => {
        /* non-fatal — the block just stays hidden */
      });
    return () => {
      cancelled = true;
    };
  }, [open]);

  /* Other components (e.g. the plan banner) open the settings modal by
   * dispatching weknora:open-settings with the section as detail. */
  useEffect(() => {
    const onOpen = (e: Event) => {
      setSettingsSection((e as CustomEvent<string>).detail || "general");
      setSettingsOpen(true);
    };
    window.addEventListener("weknora:open-settings", onOpen);
    return () => window.removeEventListener("weknora:open-settings", onOpen);
  }, []);
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => e.key === "Escape" && setOpen(false);
    /* Outside-click: a fixed backdrop won't work here — the sidebar's
     * transform makes `position: fixed` resolve against the <aside>, not
     * the viewport, so the overlay would only cover the 264px rail. */
    const onDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) {
        setOpen(false);
      }
    };
    window.addEventListener("keydown", onKey);
    document.addEventListener("mousedown", onDown);
    return () => {
      window.removeEventListener("keydown", onKey);
      document.removeEventListener("mousedown", onDown);
    };
  }, [open]);

  const openSettings = (section: string) => {
    setOpen(false);
    setSettingsSection(section);
    setSettingsOpen(true);
  };

  const signOut = async () => {
    await auth.logout();
    router.push("/login");
  };

  const name = auth.user?.username ?? "";
  const initials = (name || "?").slice(0, 2).toUpperCase();
  const avatarUrl = useAvatarUrl(auth.user?.avatar);
  /* Spaces the person can open: "Cá nhân" (a member's own chats, uploads
   * and package; not for a SuperAdmin) and each organization. */
  const spaces = auth.memberships.filter((m) => Number(m.tenant_id) > 0);
  const showSpaces = spaces.length > 0 && (!isSystemAdmin || spaces.length > 1);
  const currentOrgId = auth.personalSpace ? "" : String(auth.selectedTenantId ?? auth.tenant?.id ?? "");
  const roleLabel = isSystemAdmin
    ? t("acct.roleSystem")
    : auth.personalSpace
      ? t("space.personal")
      : role === "admin" || role === "owner"
      ? t("acct.roleAdmin")
      : isGuest
        ? t("acct.roleGuest")
        : t("acct.roleMember");
  const quotaRange = usage?.entitlement ? quotaPeriod(usage.entitlement.limits) : null;

  return (
    <div className="relative" ref={rootRef}>
      <button
        type="button"
        onClick={() => setOpen((v) => !v)}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label={compact ? name || t("user.settings") : undefined}
        className={`flex items-center gap-2 rounded-[10px] px-2 py-1.5 text-left transition-colors hover:bg-surface-strong ${compact ? "" : "w-full"}`}
      >
        <span className="flex h-8 w-8 shrink-0 items-center justify-center overflow-hidden rounded-full bg-gradient-to-br from-sky-500 to-indigo-500 text-[11px] font-semibold text-white">
          {avatarUrl ? (
            // eslint-disable-next-line @next/next/no-img-element -- authenticated blob URL, not a Next asset
            <img src={avatarUrl} alt="" className="h-8 w-8 object-cover" />
          ) : (
            initials
          )}
        </span>
        {!compact && (
          <span className="min-w-0 flex-1">
            <span className="block truncate text-[14.5px] font-semibold leading-tight text-ink">
              {name || "—"}
            </span>
            <span className="block truncate text-[12.5px] leading-tight text-muted">
              {roleLabel}
            </span>
          </span>
        )}
        {((isSystemAdmin && pending > 0) || invites > 0) && (
          <span className="badge-pill shrink-0 border border-amber-500/20 bg-amber-500/10 text-amber-600">
            {(isSystemAdmin ? pending : 0) + invites}
          </span>
        )}
        <IconChevronUp className={`h-4 w-4 shrink-0 text-muted-soft ${placement === "down" ? "rotate-180" : ""}`} />
      </button>

      {open && (
        <div
          role="dialog"
          aria-label={name || t("user.settings")}
          className={`acct-menu card absolute z-50 w-[272px] max-w-[calc(100vw-1.5rem)] p-1.5 shadow-[0_4px_16px_rgba(0,0,0,0.04)] ${
            placement === "down" ? "right-0 top-full mt-2" : "bottom-full left-0 mb-2"
          }`}
        >
          {/* account card */}
          <div className="flex items-center gap-3 px-2.5 py-2.5">
            <span className="flex h-9 w-9 shrink-0 items-center justify-center overflow-hidden rounded-full bg-gradient-to-br from-sky-500 to-indigo-500 text-[13px] font-semibold text-white">
              {avatarUrl ? (
                // eslint-disable-next-line @next/next/no-img-element -- authenticated blob URL, not a Next asset
                <img src={avatarUrl} alt="" className="h-9 w-9 object-cover" />
              ) : (
                initials
              )}
            </span>
            <div className="min-w-0">
              <div className="truncate text-[14px] font-medium text-ink">{name}</div>
              <div className="caption truncate text-muted">{roleLabel}</div>
            </div>
          </div>
          <div className="my-1 border-t border-hairline" />

          {showSpaces && (
            <>
              <div className="caption px-3 pb-1 pt-1.5 text-muted">{t("space.title")}</div>
              {!isSystemAdmin && (
                <button
                  type="button"
                  className="nav-item w-full"
                  aria-current={auth.personalSpace ? "true" : undefined}
                  onClick={() => {
                    setOpen(false);
                    if (!auth.personalSpace) auth.switchSpace("personal");
                  }}
                >
                  <IconUser className="h-[18px] w-[18px] shrink-0" />
                  <span className="min-w-0 flex-1 truncate text-left">{t("space.personal")}</span>
                  {auth.personalSpace && <IconCheck className="h-4 w-4 shrink-0 text-primary" />}
                </button>
              )}
              {spaces.map((m) => {
                const current = String(m.tenant_id) === currentOrgId;
                return (
                  <button
                    key={m.tenant_id}
                    type="button"
                    className="nav-item w-full"
                    aria-current={current ? "true" : undefined}
                    onClick={() => {
                      setOpen(false);
                      if (!current) auth.switchSpace(String(m.tenant_id));
                    }}
                  >
                    <IconBook className="h-[18px] w-[18px] shrink-0" />
                    <span className="min-w-0 flex-1 truncate text-left">{m.tenant_name || t("space.orgFallback", { id: m.tenant_id })}</span>
                    {current && <IconCheck className="h-4 w-4 shrink-0 text-primary" />}
                  </button>
                );
              })}
              {!isSystemAdmin && <p className="caption px-3 pb-1.5 pt-0.5 text-muted-soft">{t("space.hint")}</p>}
              <div className="my-1 border-t border-hairline" />
            </>
          )}

          {invites > 0 && (
            <>
              <button
                type="button"
                className="nav-item w-full"
                onClick={() => {
                  setOpen(false);
                  router.push(INVITATIONS_PATH);
                }}
              >
                <IconUser className="h-[18px] w-[18px] shrink-0" />
                <span className="min-w-0 flex-1 truncate text-left">{t("invites.menu")}</span>
                <span className="badge-pill shrink-0 border border-amber-500/20 bg-amber-500/10 text-amber-600">{invites}</span>
              </button>
              <div className="my-1 border-t border-hairline" />
            </>
          )}

          {usage?.user && (
            <div className="px-3 py-2">
              <div className="caption mb-1 text-muted">{t("acct.usageTitle")}</div>
              <div className="flex items-center justify-between text-[12.5px]">
                <span className="text-muted">{t("acct.usageToday")}</span>
                <span className="text-ink">
                  {t("acct.usageLine", {
                    questions: usage.user.today.questions.toLocaleString(),
                    tokens: formatTokens(usage.user.today.tokens),
                  })}
                </span>
              </div>
              <div className="flex items-center justify-between text-[12.5px]">
                <span className="text-muted">{t("acct.usageMonth")}</span>
                <span className="text-ink">
                  {t("acct.usageLine", {
                    questions: usage.user.month.questions.toLocaleString(),
                    tokens: formatTokens(usage.user.month.tokens),
                  })}
                </span>
              </div>
              {usage.entitlement ? (
                <div className="mt-1.5 border-t border-hairline pt-1.5">
                  <div className="flex items-center justify-between text-[12.5px]">
                    <span className="text-muted">{t("acct.plan")}</span>
                    <UsagePlanPill entitlement={usage.entitlement} />
                  </div>
                  {usage.entitlement.limits.map((l, i) => (
                    <div key={i} className="flex items-center justify-between text-[12.5px]">
                      <span className="text-muted">
                        {l.metric === "tokens" ? t("acct.planTokens") : t("acct.planQuestions")}/
                        {l.period === "day" ? t("acct.planDay") : t("acct.planMonth")}
                      </span>
                      <span className={l.exhausted ? "text-error" : "text-ink"}>
                        {l.limit > 0
                          ? t("acct.planRemaining", {
                              remaining: l.metric === "tokens" ? formatTokens(l.remaining) : l.remaining.toLocaleString(),
                              limit: l.metric === "tokens" ? formatTokens(l.limit) : l.limit.toLocaleString(),
                            })
                          : t("acct.planUnlimited")}
                      </span>
                    </div>
                  ))}
                  {quotaRange && (
                    <div className="text-[11.5px] text-muted">{t("usg.quotaPeriod", { from: quotaRange.from, to: quotaRange.to })}</div>
                  )}
                </div>
              ) : usage.enforced && !isSystemAdmin ? (
                <div className="caption mt-1.5 border-t border-hairline pt-1.5 text-error">{t("acct.planNone")}</div>
              ) : null}
              {!isSystemAdmin && (
                <button type="button" className="caption mt-1.5 block w-full text-left text-muted underline hover:text-ink" onClick={() => openSettings("billing")}>
                  {/* a member covered by the Tổ chức package: a personal one pays
                      only where the Tổ chức package does not cover them
                      (lapsed, no seat) and in "Cá nhân" */}
                  {usage.entitlement?.source === "tenant" && !usage.entitlement.expired && role !== "admin" && role !== "owner"
                    ? t("acct.buyPersonalPlan")
                    : t("acct.buyPlan")}
                </button>
              )}
            </div>
          )}
          {usage?.user && <div className="my-1 border-t border-hairline" />}

          {isSystemAdmin && (
            <button
              type="button"
              className="nav-item"
              onClick={() => openSettings("abbreviations")}
            >
              <IconBook className="h-[18px] w-[18px] shrink-0" />
              <span className="min-w-0 flex-1 truncate text-left">
                {t("acct.pendingAbbrev")}
              </span>
              {pending > 0 ? (
                <span className="badge-pill shrink-0 border border-amber-500/20 bg-amber-500/10 text-amber-600">
                  {pending}
                </span>
              ) : (
                <IconChevronRight className="h-4 w-4 shrink-0 text-muted-soft" />
              )}
            </button>
          )}
          <button
            type="button"
            className="nav-item"
            onClick={() => openSettings("general")}
          >
            <IconSettings className="h-[18px] w-[18px] shrink-0" />
            <span className="flex-1 text-left">{t("user.settings")}</span>
          </button>
          {/* desktop only, like the install card on the login page */}
          <button
            type="button"
            className="nav-item max-[800px]:hidden [@media(hover:none)_and_(pointer:coarse)]:hidden"
            onClick={() => {
              setOpen(false);
              setWordInstallOpen(true);
            }}
          >
            <IconDownload className="h-[18px] w-[18px] shrink-0" />
            <span className="flex-1 text-left">{t("auth.addinInstall")}</span>
          </button>
          <a
            href={HELP_PATH}
            target="_blank"
            rel="noopener noreferrer"
            className="nav-item"
            onClick={() => setOpen(false)}
          >
            <IconInfoCircle className="h-[18px] w-[18px] shrink-0" />
            <span className="flex-1 text-left">{t("acct.help")}</span>
            <IconExternal className="h-3.5 w-3.5 shrink-0 text-muted-soft" />
          </a>
          {isSystemAdmin && (
            <button
              type="button"
              className="nav-item"
              onClick={() => {
                setOpen(false);
                router.push(ADMIN_PATH);
              }}
            >
              <IconPulse className="h-[18px] w-[18px] shrink-0" />
              <span className="flex-1 text-left">{t("adminPage.title")}</span>
            </button>
          )}

          <div className="my-1 border-t border-hairline" />
          <div className="flex items-center justify-between px-3 py-2">
            <span className="text-[13px] text-muted">{t("user.language")}</span>
            <div className="flex items-center gap-1 rounded-full bg-surface-strong p-0.5">
              {LOCALES.map((l) => (
                <button
                  key={l.id}
                  type="button"
                  onClick={() => setLocale(l.id)}
                  className={`rounded-full px-2.5 py-1 text-[12px] font-medium transition-colors ${
                    locale === l.id
                      ? "bg-surface-card text-ink shadow-[0_1px_3px_rgba(0,0,0,0.06)]"
                      : "text-muted hover:text-ink"
                  }`}
                >
                  {l.label}
                </button>
              ))}
            </div>
          </div>

          <div className="my-1 border-t border-hairline" />
          <button
            type="button"
            className="nav-item w-full text-left"
            onClick={() => void signOut()}
          >
            <IconLogout className="h-[18px] w-[18px] shrink-0" />
            {t("user.signOut")}
          </button>
        </div>
      )}

      <SettingsModal
        open={settingsOpen}
        onClose={() => setSettingsOpen(false)}
        initialSection={settingsSection}
        pendingAbbrev={pending}
      />
      <WordAddinInstallModal open={wordInstallOpen} onClose={() => setWordInstallOpen(false)} />
    </div>
  );
}
