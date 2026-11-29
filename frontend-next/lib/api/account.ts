/* Self-service rights over one's own account (Decree 13/2023/NĐ-CP): a copy
 * of one's data, deleting the account, moving it to another address, and
 * the SuperAdmin deletion of an account. Identity comes from the token. */
import { ApiError, apiDel, apiDownloadNamed, apiPost } from "@/lib/api-client";

export type AccountDeletionResult = {
  user_id: string;
  removed: Record<string, number>;
  tenants_deleted: number[] | null;
  tenants_kept: { id: number; name: string; reason: string }[] | null;
  files_deleted: number;
  files_failed: number;
};

/** GET /auth/me/export → the .zip and the server's file name. */
export function exportMyData(): Promise<{ blob: Blob; fileName: string | null }> {
  return apiDownloadNamed("/api/v1/auth/me/export");
}

export function deleteMyAccount(password: string, totpCode?: string) {
  return apiPost<{ success: boolean; data?: AccountDeletionResult }>("/api/v1/auth/me/delete", {
    password,
    totp_code: totpCode ?? "",
  });
}

export function requestEmailChange(newEmail: string, password: string) {
  return apiPost<{ success: boolean; pending_email?: string }>("/api/v1/auth/me/email", {
    new_email: newEmail,
    password,
  });
}

/** Public: the link mailed to the new address. */
export function confirmEmailChange(token: string) {
  return apiPost<{ success: boolean; email?: string }>("/api/v1/auth/email/change/confirm", { token });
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
