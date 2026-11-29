/* "Xoá" row action of the SuperAdmin user list: deletes an account after a
 * confirmation (DELETE /system/admin/users/:user_id). Self-contained so the
 * user list page only mounts it. A SuperAdmin must be revoked first. */
"use client";

import { useState } from "react";
import { useConfirm } from "@/components/confirm-dialog";
import { useToast } from "@/components/toast";
import { useT } from "@/lib/i18n";
import { accountDeletionRefusal, adminDeleteUser } from "@/lib/api/account";
import { userErrorMessage } from "@/lib/user-error";

export function AdminDeleteUserButton({
  user,
  disabled,
  onDeleted,
}: {
  user: { id: string; username: string; email: string; is_system_admin?: boolean };
  disabled?: boolean;
  onDeleted: () => void;
}) {
  const { t } = useT();
  const confirm = useConfirm();
  const toast = useToast();
  const [busy, setBusy] = useState(false);
  const superAdmin = !!user.is_system_admin;

  const run = async () => {
    const ok = await confirm({
      title: t("usrp.deleteTitle"),
      message: t("usrp.deleteBody", { name: user.username, email: user.email }),
      confirmLabel: t("usrp.deleteCta"),
      danger: true,
    });
    if (!ok) return;
    setBusy(true);
    try {
      const res = await adminDeleteUser(user.id);
      const kept = res.data?.tenants_kept ?? [];
      toast.success(
        kept.length
          ? `${t("usrp.deleteDone")}. ${t("acctSelf.keptTenants", { names: kept.map((k) => k.name).join(", ") })}`
          : t("usrp.deleteDone"),
      );
      onDeleted();
    } catch (e) {
      const refusal = accountDeletionRefusal(e);
      if (refusal?.reason === "sole_owner") toast.error(t("usrp.deleteSoleOwner", { tenant: refusal.tenantName ?? "" }));
      else if (refusal?.reason === "sole_admin") toast.error(t("usrp.deleteSoleAdmin", { tenant: refusal.tenantName ?? "" }));
      else if (refusal?.reason === "system_admin") toast.error(t("usrp.deleteSuperTip"));
      else if (refusal?.reason === "refund_open")
        toast.error(refusal.tenantName ? t("acctSelf.err.refundOpenOrg", { tenant: refusal.tenantName }) : t("acctSelf.err.refundOpen"));
      else toast.error(userErrorMessage(e, t, "common.error"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <button
      type="button"
      className="btn btn-row btn-soft text-error"
      onClick={() => void run()}
      disabled={disabled || busy || superAdmin}
      title={superAdmin ? t("usrp.deleteSuperTip") : t("usrp.deleteCta")}
      aria-label={t("usrp.deleteCta")}
    >
      {busy ? "…" : t("usrp.deleteCta")}
    </button>
  );
}
