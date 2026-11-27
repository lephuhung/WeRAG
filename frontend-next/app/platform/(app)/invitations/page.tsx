/* Lời mời vào tổ chức: the invitations waiting for the signed-in person's
 * answer (the org_invitation notice links here). Joining needs their
 * consent; it only adds the organization's documents — their own chats,
 * uploads and package stay in "Cá nhân" (the space switcher in the account
 * menu). */
"use client";

import { useCallback, useEffect, useState } from "react";
import { acceptInvitation, declineInvitation, listMyInvitations, type TenantInvitation } from "@/lib/api/tenants";
import { useAuth } from "@/lib/auth";
import { formatDateTime } from "@/lib/datetime";
import { useT } from "@/lib/i18n";
import { INVITATIONS_CHANGED_EVENT } from "@/lib/invitations";
import { userErrorMessage } from "@/lib/user-error";
import { useToast } from "@/components/toast";

export default function InvitationsPage() {
  const { t, locale } = useT();
  const toast = useToast();
  const auth = useAuth();
  const [items, setItems] = useState<TenantInvitation[] | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [busyId, setBusyId] = useState<number | null>(null);

  const load = useCallback(async () => {
    setLoadFailed(false);
    try {
      const res = await listMyInvitations();
      setItems(res.data?.invitations ?? []);
    } catch {
      setLoadFailed(true);
      setItems((prev) => prev ?? []);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load]);

  const answer = async (inv: TenantInvitation, accept: boolean) => {
    setBusyId(inv.id);
    try {
      if (accept) {
        await acceptInvitation(inv.id);
        toast.success(t("invites.joined", { org: inv.tenant_name || t("invites.anOrg") }));
        await auth.refreshMe();
      } else {
        await declineInvitation(inv.id);
        toast.info(t("invites.declined"));
      }
      window.dispatchEvent(new Event(INVITATIONS_CHANGED_EVENT));
      await load();
    } catch (err) {
      toast.error(userErrorMessage(err, t, "invites.answerFailed"));
      await load();
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div className="flex-1 overflow-y-auto">
      <div className="mx-auto w-full max-w-[760px] px-4 py-6 sm:px-8 sm:py-10">
        <h1 className="title-lg mb-2">{t("invites.title")}</h1>
        <p className="body-sm mb-6 text-muted">{t("invites.intro")}</p>

        {items === null ? (
          <p className="caption text-muted">{t("common.loading")}</p>
        ) : loadFailed && items.length === 0 ? (
          <div className="card flex flex-col items-center px-4 py-12 text-center">
            <p className="body-sm text-muted">{t("invites.loadFailed")}</p>
            <button type="button" className="btn btn-outline btn-sm mt-4" onClick={() => void load()}>
              {t("invites.retry")}
            </button>
          </div>
        ) : items.length === 0 ? (
          <div className="card px-4 py-12 text-center">
            <p className="body-sm text-muted">{t("invites.empty")}</p>
          </div>
        ) : (
          <ul className="space-y-3">
            {items.map((inv) => {
              const org = inv.tenant_name || t("invites.anOrg");
              const role = inv.role === "admin" || inv.role === "owner" ? t("acct.roleAdmin") : t("acct.roleMember");
              const inviter = inv.inviter_name || inv.inviter_email || "";
              const busy = busyId === inv.id;
              return (
                <li key={inv.id} className="card px-4 py-4 sm:px-5">
                  <div className="title-sm">{org}</div>
                  <p className="body-sm mt-1 text-muted">
                    {inviter ? t("invites.fromWithRole", { name: inviter, role }) : t("invites.role", { role })}
                  </p>
                  {inv.message && <p className="body-sm mt-2 whitespace-pre-wrap">{inv.message}</p>}
                  <p className="caption mt-2 text-muted-soft">
                    {t("invites.expires", { at: formatDateTime(inv.expires_at, locale) })}
                  </p>
                  <div className="mt-4 flex flex-wrap justify-end gap-3">
                    <button
                      type="button"
                      className="btn btn-outline btn-sm"
                      disabled={busy}
                      onClick={() => void answer(inv, false)}
                    >
                      {t("invites.decline")}
                    </button>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busy}
                      onClick={() => void answer(inv, true)}
                    >
                      {t("invites.accept")}
                    </button>
                  </div>
                </li>
              );
            })}
          </ul>
        )}
      </div>
    </div>
  );
}
