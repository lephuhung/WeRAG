"use client";

import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import {
  apiGet,
  clearTokens,
  getTokens,
  isPersonalSpaceSelected,
  setPersonalSpaceSelected,
  setTokens,
} from "@/lib/api-client";
import { DEFAULT_POST_LOGIN_ROUTE } from "@/lib/safe-next";
import { isStaleTenantGuest, loadWithStaleTenantRecovery } from "@/lib/auth-recovery";
import { useT } from "@/lib/i18n";
import { resolveMembershipState, type MembershipState } from "@/lib/tenant-roles";
import { isGuestAccount } from "@/lib/guest-chat";

/* Mirrors frontend/src/api/auth/index.ts LoginResponse + UserInfo shapes (subset). */

export type UserInfo = {
  id: string;
  username: string;
  email: string;
  avatar?: string;
  tenant_id?: number;
  can_access_all_tenants?: boolean;
  is_system_admin?: boolean;
  preferences?: { language?: string | null; work_unit?: string | null; province_id?: string | null };
  /** ISO time the account was created (the welcome banner's window). */
  created_at?: string;
  /** When the address was confirmed; null while the activation mail is
   * unopened. */
  email_verified_at?: string | null;
};

export type TenantInfo = {
  id: number | string;
  name: string;
  description?: string;
};

type AuthState = {
  user: UserInfo | null;
  tenant: TenantInfo | null;
  memberships: Array<{ tenant_id: number; tenant_name?: string; role: string }>;
  /* Account kind from /auth/me membership_state ("guest" until loaded). A
   * SuperAdmin without a selected unit is a normal state, not an error. */
  membershipState: MembershipState;
  /* /auth/me capabilities.can_create_tenant: this deployment lets the user
   * create an organization (POST /tenants). A guest is pointed there. */
  canCreateTenant: boolean;
  /* /auth/me email_verification_pending: the address is unconfirmed and
   * the next password sign-in would be refused (the app shell reminds and
   * offers a resend). Optional: the Word add-in's preview context omits it. */
  emailVerificationPending?: boolean;
  isLoggedIn: boolean;
  ready: boolean;
};

/* Result of a sign-in attempt: `null` means the sign-in worked, otherwise
 * the object carries the message to show and whether the server asked for a
 * two-factor code. The `null` case keeps the old contract (a string error
 * or nothing) for the other consumers of this module. */
export type LoginResult = {
  error: string | null;
  twoFactorRequired: boolean;
  /** Right password, but the address has not been confirmed yet (the
   * activation mail); the page offers to resend it. */
  emailVerificationRequired?: boolean;
  /** Too many wrong attempts: sign-in of this address is locked for this
   * many minutes (HTTP 429, code LOGIN_LOCKED). */
  loginLockedMinutes?: number;
  /** Too many sign-in requests from this network (HTTP 429). */
  tooManyRequests?: boolean;
  /** A double submit refused while the first attempt is still being
   * checked (HTTP 429 LOGIN_BUSY): retry in a moment. */
  loginBusy?: boolean;
  /** The server could not judge the sign-in (HTTP 5xx). */
  serverError?: boolean;
};

/* Exported for the Word add-in's browser preview (src/dev/preview-app.tsx
 * there), which provides a fake session. */
export const AuthContext = createContext<
  AuthState & {
    login: (email: string, password: string, twoFactorCode?: string) => Promise<LoginResult | null>;
    logout: () => Promise<void>;
    refreshMe: () => Promise<boolean>;
    selectedTenantId: string | null;
    setSelectedTenant: (id: string | null) => void;
    /* "Cá nhân" is the selected space: the person's own chats, uploads and
     * package (as a Guest), while their organizations stay in
     * `memberships`. In it `tenant` / `selectedTenantId` are null and
     * `membershipState` is "guest", so every screen behaves as for a Guest. */
    personalSpace: boolean;
    /* Opens a space: an organization id or "personal". Reloads the app (at
     * `next`, an app path, or the new-chat page) so every list is read
     * again in the new space. */
    switchSpace: (space: string, next?: string) => void;
  }
>({
  user: null,
  tenant: null,
  memberships: [],
  membershipState: "guest",
  canCreateTenant: false,
  isLoggedIn: false,
  ready: false,
  login: async () => null,
  logout: async () => {},
  refreshMe: async () => false,
  selectedTenantId: null,
  setSelectedTenant: () => {},
  personalSpace: false,
  switchSpace: () => {},
});

const TENANT_KEY = "weknora_selected_tenant_id";
/* api-client.ts PERSONAL_KEY: "Cá nhân" selected. */
const PERSONAL_SPACE_STORAGE_KEY = "weknora_personal_space";

export function AuthProvider({ children }: { children: React.ReactNode }) {
  const [user, setUser] = useState<UserInfo | null>(null);
  const [tenant, setTenant] = useState<TenantInfo | null>(null);
  const [memberships, setMemberships] = useState<AuthState["memberships"]>([]);
  const [membershipState, setMembershipState] = useState<MembershipState>("guest");
  const [canCreateTenant, setCanCreateTenant] = useState(false);
  const [emailVerificationPending, setEmailVerificationPending] = useState(false);
  const [ready, setReady] = useState(false);
  const [selectedTenantId, setSelectedTenantId] = useState<string | null>(null);
  const [personalSelected, setPersonalSelected] = useState(false);
  const { setLocale } = useT();

  useEffect(() => {
    try {
      setSelectedTenantId(localStorage.getItem(TENANT_KEY));
    } catch {
      /* ignore */
    }
    setPersonalSelected(isPersonalSpaceSelected());
    void refreshMe();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const refreshMe = useCallback(async () => {
    if (!getTokens().token) {
      setReady(true);
      return false;
    }
    /* A stored tenant id can go stale while the session is still valid —
     * the loader below retries once without X-Tenant-ID, so a stale
     * selection (or a transient blip) no longer signs the user out. */
    let tenantStored = false;
    try {
      tenantStored = localStorage.getItem(TENANT_KEY) != null;
    } catch {
      /* private mode */
    }
    const outcome = await loadWithStaleTenantRecovery(
      (skipTenant) =>
        apiGet<{
          success: boolean;
          data?: {
            user: UserInfo;
            tenant?: TenantInfo | null;
            memberships?: AuthState["memberships"];
            membership_state?: string;
            tenant_required?: boolean;
            capabilities?: { can_create_tenant?: boolean };
            email_verification_pending?: boolean;
          };
        }>("/api/v1/auth/me", skipTenant ? { skipTenant: true } : { organizationScope: true }),
      tenantStored,
    );
    if (outcome.kind === "transient") {
      /* Network blip / 5xx: retain tokens and session state — the next
       * refreshMe retries with the same credentials. */
      setReady(true);
      return false;
    }
    if (outcome.kind === "ok") {
      const res = outcome.value;
      if (res.success && res.data?.user) {
        setUser(res.data.user);
        setTenant(res.data.tenant ?? null);
        setMemberships(res.data.memberships ?? []);
        setCanCreateTenant(res.data.capabilities?.can_create_tenant === true);
        setEmailVerificationPending(res.data.email_verification_pending === true);
        const state = resolveMembershipState({
          membershipState: res.data.membership_state,
          isSystemAdmin: res.data.user.is_system_admin === true,
          memberships: res.data.memberships,
        });
        setMembershipState(state);
        /* Only a member has a personal space apart from an organization: a
         * Guest is always in it, a SuperAdmin has none. */
        if (state !== "member" && isPersonalSpaceSelected()) {
          setPersonalSpaceSelected(false);
        }
        setPersonalSelected(state === "member" && isPersonalSpaceSelected());
        /* Seed the X-Tenant-ID override from the session tenant when nothing
         * is stored. Without this, weknora_selected_tenant_id stays empty
         * after login and the header is never sent — every request silently
         * scopes to the JWT tenant even after the user "switches". Matches
         * Vue's effective-tenant fallback (selectedTenantId || tenant.id).
         * After a stale-tenant recovery the stored id is known-bad: drop it
         * first so the session tenant below replaces it instead of the
         * stale value surviving. */
        const staleGuest = isStaleTenantGuest(res.data);
        if (outcome.recoveredFromStaleTenant || staleGuest) {
          try {
            localStorage.removeItem(TENANT_KEY);
          } catch {
            /* private mode */
          }
          setSelectedTenantId(null);
        }
        /* A Guest's users.tenant_id is the stale tenant itself — seed only
         * from a tenant the server actually resolved. */
        const sessionTenantId =
          res.data.tenant?.id ?? (staleGuest ? undefined : res.data.user?.tenant_id);
        if (sessionTenantId != null && Number(sessionTenantId) > 0) {
          try {
            const current = localStorage.getItem(TENANT_KEY);
            if (!current || current === "undefined" || current === "null") {
              const sid = String(sessionTenantId);
              localStorage.setItem(TENANT_KEY, sid);
              setSelectedTenantId(sid);
            }
          } catch {
            /* private mode */
          }
        }
        /* The account's saved UI language wins over this browser's
         * localStorage; persist=false so applying it doesn't echo a
         * preferences write back to the server. */
        const savedLang = res.data.user.preferences?.language;
        if (savedLang === "en" || savedLang === "vi") setLocale(savedLang, false);
        setReady(true);
        return true;
      }
    }
    /* Confirmed invalid authentication (401/403 even without the tenant
     * header) or a success envelope with no user: the session is unusable. */
    clearTokens();
    setUser(null);
    setEmailVerificationPending(false);
    setReady(true);
    return false;
  }, [setLocale]);

  const login = useCallback(
    async (email: string, password: string, twoFactorCode?: string): Promise<LoginResult | null> => {
      const res = await fetch("/api/v1/auth/login", {
        method: "POST",
        headers: { "Content-Type": "application/json", "Accept-Language": "vi-VN" },
        body: JSON.stringify({ email, password, two_factor_code: twoFactorCode ?? "" }),
      });
      const data = (await res.json()) as {
        success: boolean;
        message?: string;
        token?: string;
        refresh_token?: string;
        two_factor_required?: boolean;
        email_verification_required?: boolean;
        login_locked?: boolean;
        lock_minutes?: number;
        retry_after_seconds?: number;
        code?: string;
        active_tenant?: { id?: number | string };
        tenant?: { id?: number | string };
        user?: { tenant_id?: number | string };
      };
      if (res.status === 429) {
        if (data.login_locked) {
          // the time left, not the lock length: a lock 10 minutes old says 5
          const minutes = data.retry_after_seconds ? Math.ceil(data.retry_after_seconds / 60) : data.lock_minutes || 15;
          return { error: data.message ?? "Sign-in temporarily locked", twoFactorRequired: false, loginLockedMinutes: Math.max(1, minutes) };
        }
        if (data.code === "LOGIN_BUSY") {
          // a double submit while the first is still checked: nothing is locked
          return { error: data.message ?? "Please retry", twoFactorRequired: false, loginBusy: true };
        }
        return { error: data.message ?? "Too many requests", twoFactorRequired: false, tooManyRequests: true };
      }
      if (res.status >= 500) {
        return { error: "Sign in failed", twoFactorRequired: false, serverError: true };
      }
      /* The credentials are right but the account needs the 6-digit code
       * from the authenticator app — no tokens are issued yet. */
      if (data.two_factor_required) {
        return { error: null, twoFactorRequired: true };
      }
      if (data.email_verification_required) {
        return { error: data.message ?? "Email address not confirmed", twoFactorRequired: false, emailVerificationRequired: true };
      }
      if (!res.ok || !data.success || !data.token) {
        return { error: data.message ?? "Sign in failed", twoFactorRequired: false };
      }
      setTokens(data.token, data.refresh_token ?? "");
      const tenantId =
        data.active_tenant?.id ?? data.tenant?.id ?? data.user?.tenant_id;
      if (tenantId && Number(tenantId) > 0) {
        localStorage.setItem(TENANT_KEY, String(tenantId));
        setSelectedTenantId(String(tenantId));
      } else {
        /* No tenant in the response (a guest account): a previously stored
         * workspace would be stale, so drop it. */
        try {
          localStorage.removeItem(TENANT_KEY);
        } catch {
          /* private mode */
        }
        setSelectedTenantId(null);
      }
      await refreshMe();
      return null;
    },
    [refreshMe],
  );

  const logout = useCallback(async () => {
    try {
      const { token } = getTokens();
      if (token) {
        await fetch("/api/v1/auth/logout", {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Accept-Language": "vi-VN",
            Authorization: `Bearer ${token}`,
          },
          body: "{}",
        });
      }
    } catch {
      /* best effort */
    }
    clearTokens();
    setUser(null);
    setTenant(null);
    setMemberships([]);
    setMembershipState("guest");
    setCanCreateTenant(false);
    setEmailVerificationPending(false);
    setSelectedTenantId(null);
    setPersonalSelected(false);
    setPersonalSpaceSelected(false);
    try {
      localStorage.removeItem(TENANT_KEY);
      // the invite sign-up's "activation mail sent" note
      // (ACTIVATION_SENT_KEY in lib/email-verify-banner.ts)
      sessionStorage.removeItem("werag.activationMailSent");
    } catch {
      /* ignore */
    }
  }, []);

  const setSelectedTenant = useCallback((id: string | null) => {
    setSelectedTenantId(id);
    try {
      if (id) localStorage.setItem(TENANT_KEY, id);
      else localStorage.removeItem(TENANT_KEY);
    } catch {
      /* ignore */
    }
  }, []);

  const switchSpace = useCallback((space: string, next?: string) => {
    if (space === "personal") {
      setPersonalSpaceSelected(true);
    } else {
      setPersonalSpaceSelected(false);
      try {
        localStorage.setItem(TENANT_KEY, space);
      } catch {
        /* private mode */
      }
    }
    window.location.assign(next && next.startsWith("/platform/") ? next : DEFAULT_POST_LOGIN_ROUTE);
  }, []);

  /* Another tab switched space or organization: this tab's lists and
   * pickers belong to the old one, and its requests would now carry the new
   * space — reload it in the new space rather than mix the two. */
  useEffect(() => {
    const onStorage = (e: StorageEvent) => {
      if (e.key !== PERSONAL_SPACE_STORAGE_KEY && e.key !== TENANT_KEY) return;
      if (e.oldValue === e.newValue) return;
      /* sign-out clears both keys; the auth guard handles that tab */
      if (!getTokens().token) return;
      window.location.reload();
    };
    window.addEventListener("storage", onStorage);
    return () => window.removeEventListener("storage", onStorage);
  }, []);

  const personalSpace = personalSelected && membershipState === "member";
  const value = useMemo(
    () => ({
      user,
      tenant: personalSpace ? null : tenant,
      memberships,
      membershipState: personalSpace ? ("guest" as MembershipState) : membershipState,
      canCreateTenant,
      emailVerificationPending,
      isLoggedIn: Boolean(user),
      ready,
      login,
      logout,
      refreshMe,
      selectedTenantId: personalSpace ? null : selectedTenantId,
      setSelectedTenant,
      personalSpace,
      switchSpace,
    }),
    [user, tenant, memberships, membershipState, canCreateTenant, emailVerificationPending, ready, login, logout, refreshMe, selectedTenantId, setSelectedTenant, personalSpace, switchSpace],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  return useContext(AuthContext);
}

/* Role of the current user inside the active workspace, plus the common
 * permission booleans. The human role model is Admin | Member at tenant
 * scope plus platform SuperAdmin (user.is_system_admin); "owner" is a
 * legacy backend alias treated as admin until the reviewed migration.
 * A missing/unknown role means member-level (fail closed). */
export function useTenantRole() {
  const auth = useAuth();
  const role =
    auth.memberships.find(
      (m) => String(m.tenant_id) === String(auth.selectedTenantId ?? auth.tenant?.id ?? ""),
    )?.role ?? "";
  const isSystemAdmin = auth.user?.is_system_admin === true;
  const isOwner = isSystemAdmin || role === "owner";
  const isTenantAdmin = isSystemAdmin || role === "admin" || role === "owner";
  const membershipState = auth.membershipState;
  return {
    role,
    isSystemAdmin,
    isOwner,
    isAdminOrOwner: isOwner || role === "admin",
    isTenantAdmin,
    membershipState,
    /* Only once /auth/me answered: the "guest" default must not flash a
     * guest notice while the session is still loading. */
    isGuest: isGuestAccount({ loggedIn: auth.isLoggedIn, membershipState, isSystemAdmin }),
  };
}
