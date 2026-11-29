/* Self-service rights over one's own account (Decree 13/2023/NĐ-CP): a copy
 * of one's data, deleting the account, moving it to another address, and
 * the SuperAdmin deletion of an account. Identity comes from the token. */
import { ApiError, apiDel, apiDownloadNamed, apiGet, apiPost } from "@/lib/api-client";

export type AccountDeletionKB = { id: string; name: string; tenant_id: number; reason?: string };

export type AccountDeletionTenant = {
  id: number;
  name: string;
  delete_kbs: AccountDeletionKB[] | null;
  keep_kbs: AccountDeletionKB[] | null;
};

export type AccountDeletionPreview = {
  tenants: AccountDeletionTenant[];
  /* false: an OIDC account confirms the deletion by a mailed link */
  has_password: boolean;
  two_factor: boolean;
};

export type AccountDeletionResult = {
  user_id: string;
  removed: Record<string, number>;
  tenants_deleted: number[] | null;
  tenants_kept: { id: number; name: string; reason: string }[] | null;
  kbs_deleted: AccountDeletionKB[] | null;
  kbs_kept: AccountDeletionKB[] | null;
  files_deleted: number;
  files_failed: number;
};

/** GET /auth/me/export → the .zip and the server's file name. */
export function exportMyData(): Promise<{ blob: Blob; fileName: string | null }> {
  return apiDownloadNamed("/api/v1/auth/me/export");
}

/** GET /auth/me/delete/preview: the refusal (thrown) or what goes and stays. */
export function previewMyAccountDeletion() {
  return apiGet<{ success: boolean; data: AccountDeletionPreview }>("/api/v1/auth/me/delete/preview");
}

/** mail_sent: an account without password got a confirmation link instead. */
export function deleteMyAccount(password: string, totpCode?: string) {
  return apiPost<{ success: boolean; mail_sent?: boolean; email?: string; data?: AccountDeletionResult }>("/api/v1/auth/me/delete", {
    password,
    totp_code: totpCode ?? "",
  });
}

export function requestEmailChange(newEmail: string, password: string, totpCode?: string) {
  return apiPost<{ success: boolean; pending_email?: string }>("/api/v1/auth/me/email", {
    new_email: newEmail,
    password,
    totp_code: totpCode ?? "",
  });
}

/** Public: the link mailed to the new address, plus the account password. */
export function confirmEmailChange(token: string, password: string) {
  return apiPost<{ success: boolean; email?: string; user_id?: string }>("/api/v1/auth/email/change/confirm", {
    token,
    password,
  });
}

/** Public: the link mailed to the old address after a change. */
export function revertEmailChange(token: string) {
  return apiPost<{ success: boolean; email?: string }>("/api/v1/auth/email/revert", { token });
}

/** Public: the deletion link mailed to an account without password. */
export function confirmAccountDeletion(token: string) {
  return apiPost<{ success: boolean; data?: AccountDeletionResult }>("/api/v1/auth/email/delete-account/confirm", { token });
}

export function adminDeleteUser(userId: string) {
  return apiDel<{ success: boolean; data?: AccountDeletionResult }>(
    `/api/v1/system/admin/users/${encodeURIComponent(userId)}`,
  );
}

/** The refusal reason of a deletion (backend error.details.reason). */
export function accountDeletionRefusal(e: unknown): { reason: string; tenantName?: string } | null {
  if (!(e instanceof ApiError)) return null;
  const p = e.payload as { error?: { details?: unknown } } | undefined;
  const d = p?.error?.details as { reason?: unknown; tenant_name?: unknown } | undefined;
  if (!d || typeof d.reason !== "string") return null;
  return { reason: d.reason, tenantName: typeof d.tenant_name === "string" ? d.tenant_name : undefined };
}

/** The English backend message of an ApiError (for mapping to UI strings). */
export function apiErrorText(e: unknown): string {
  if (e instanceof ApiError) {
    const p = e.payload as { error?: { message?: unknown } | string; message?: unknown } | undefined;
    if (p && typeof p.error === "object" && typeof p.error?.message === "string") return p.error.message;
    if (p && typeof p.error === "string") return p.error;
    return e.message ?? "";
  }
  return e instanceof Error ? e.message : "";
}

/** The account id of the signed-in session in this browser (the user_id
 * claim of the stored access token, read locally: no request), or "". */
export function signedInUserId(token: string | null): string {
  if (!token) return "";
  try {
    const part = token.split(".")[1] ?? "";
    const json = atob(part.replace(/-/g, "+").replace(/_/g, "/"));
    const claims = JSON.parse(json) as { user_id?: unknown };
    return typeof claims.user_id === "string" ? claims.user_id : "";
  } catch {
    return "";
  }
}
