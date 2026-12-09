/* Ported from frontend/src/views/settings/TenantInfo.vue.
 * Info rows (id/name/description/status/created/storage) + leave/delete
 * danger zones with the same gating: name/description editing is
 * Tenant Admin+ (backend PUT/DELETE /tenants/:id use g.Admin());
 * leave hidden for the last owner; delete Tenant Admin+ with name-typed
 * confirmation.
 */
"use client";

import { useCallback, useEffect, useState } from "react";
import { Modal } from "@/components/modal";
import { getCurrentUser } from "@/lib/api/auth";
import { deleteTenant, fetchAllTenantMembers, leaveTenant, updateTenant, type TenantInfo as TenantRecord } from "@/lib/api/tenants";
import { useAuth, useTenantRole } from "@/lib/auth";
import { setOrgMCPAccess } from "@/lib/api/mcp-tokens";
import { Toggle } from "@/components/settings/toggle";
import { useT } from "@/lib/i18n";
import { formatDateTime } from "@/lib/datetime";
import { useConfirm } from "@/components/confirm-dialog";
import { ConsolePage } from "@/components/settings/console-page";
import { InfoRow } from "@/components/settings/info-row";
import { Loading } from "@/components/settings/loading";
import { Notice } from "@/components/settings/notice";
import { useRouter } from "next/navigation";
import {
  TENANT_NAME_MAX_LENGTH,
  normalizeTenantName,
  tenantNameErrorKey,
  validateTenantName,
} from "@/lib/tenant-name";
import { userErrorMessage } from "@/lib/user-error";

const ownerCount = (members: { role: string }[]) => members.filter((m) => m.role === "owner").length;

function formatBytes(bytes: number): string {
  if (!bytes) return "0 B";
  const k = 1024;
  const sizes = ["B", "KB", "MB", "GB", "TB"];
  const i = Math.min(Math.floor(Math.log(bytes) / Math.log(k)), sizes.length - 1);
  return `${parseFloat((bytes / Math.pow(k, i)).toFixed(2))} ${sizes[i]}`;
}

export function TenantInfo() {
  const { t, locale } = useT();
  const confirmAction = useConfirm();
  const router = useRouter();
  const auth = useAuth();

  const [info, setInfo] = useState<TenantRecord | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [ownerSnapshot, setOwnerSnapshot] = useState<{ count: number; ready: boolean }>({ count: 0, ready: false });

  const currentRole = auth.memberships.find(
    (m) => String(m.tenant_id) === String(auth.selectedTenantId ?? auth.tenant?.id ?? ""),
  )?.role;

  const load = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      const res = await getCurrentUser();
      if (res.success && res.data?.tenant) {
        setInfo(res.data.tenant as unknown as TenantRecord);
      } else {
        setError(res.message || t("tenant.loadFailed"));
      }
    } catch (err) {
      setError(userErrorMessage(err, t, "tenant.networkError"));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load, auth.selectedTenantId]);

  /* Leave gate: owners need another owner to keep the workspace alive. */
  useEffect(() => {
    const tid = info ? Number(info.id) : 0;
    const activeTid = Number(auth.selectedTenantId ?? auth.tenant?.id ?? 0);
    if (!tid || tid !== activeTid || currentRole !== "owner") {
      setOwnerSnapshot({ count: 0, ready: true });
      return;
    }
    let alive = true;
    fetchAllTenantMembers(tid)
      .then((members) => {
        if (alive) setOwnerSnapshot({ count: ownerCount(members), ready: true });
      })
      .catch(() => {
        if (alive) setOwnerSnapshot({ count: 0, ready: true });
      });
    return () => {
      alive = false;
    };
  }, [info, auth.selectedTenantId, auth.tenant?.id, currentRole]);

  const isSystemAdmin = auth.user?.is_system_admin === true;
  const effectiveRole = isSystemAdmin ? "owner" : (currentRole ?? "");
  /* Renaming or deleting a unit is the SuperAdmin's call; tenant admins
   * only manage their members. */
  const canEditTenant = isSystemAdmin;
  const activeTenantMatch = info && Number(info.id) === Number(auth.selectedTenantId ?? auth.tenant?.id ?? 0);
  const canLeave = activeTenantMatch && effectiveRole && effectiveRole !== "owner" ? true
    : ownerSnapshot.ready && ownerSnapshot.count > 1;
  const canDelete = activeTenantMatch && canEditTenant;

  const [editingName, setEditingName] = useState(false);
  const [nameDraft, setNameDraft] = useState("");
  const [savingName, setSavingName] = useState(false);

  const [editingDesc, setEditingDesc] = useState(false);
  const [descDraft, setDescDraft] = useState("");
  const [savingDesc, setSavingDesc] = useState(false);

  /* The MCP switch: an Admin's call, so members see nothing here (their
   * MCP page says whether their agent reaches the organization). */
  const { isTenantAdmin } = useTenantRole();
  const [savingMCP, setSavingMCP] = useState(false);
  const saveMCP = async (on: boolean) => {
    if (!info) return;
    setSavingMCP(true);
    setError("");
    try {
      const saved = await setOrgMCPAccess(on);
      setInfo({ ...info, mcp_member_kb_access: saved });
      // the MCP page reads the flag from the session's organization
      void auth.refreshMe();
    } catch (err) {
      setError(userErrorMessage(err, t, "tenant.mcpSaveFailed"));
    } finally {
      setSavingMCP(false);
    }
  };

  const [deleteOpen, setDeleteOpen] = useState(false);
  const [deleteConfirm, setDeleteConfirm] = useState("");
  const [deleting, setDeleting] = useState(false);

  const saveName = async () => {
    if (!info) return;
    const nameKey = validateTenantName(nameDraft);
    if (nameKey) {
      setError(t(nameKey));
      return;
    }
    const name = normalizeTenantName(nameDraft);
    if (name === info.name) {
      setEditingName(false);
      return;
    }
    setSavingName(true);
    const res = await updateTenant(Number(info.id), { name });
    setSavingName(false);
    if (res.success) {
      setInfo({ ...info, name: res.data?.name ?? name });
      setEditingName(false);
    } else {
      const serverKey = tenantNameErrorKey({ status: res.status, message: res.message });
      setError(serverKey ? t(serverKey) : res.message || t("tenant.saveNameFailed"));
    }
  };

  const saveDesc = async () => {
    if (!info) return;
    const description = descDraft.trim() ? descDraft.trim() : undefined;
    if (description === (info.description || "")) {
      setEditingDesc(false);
      return;
    }
    setSavingDesc(true);
    const res = await updateTenant(Number(info.id), { description });
    setSavingDesc(false);
    if (res.success) {
      setInfo({ ...info, description });
      setEditingDesc(false);
    } else {
      setError(res.message || t("tenant.saveDescFailed"));
    }
  };

  const leave = async () => {
    if (!info) return;
    if (!(await confirmAction({ title: t("common.confirm"), message: t("tenant.leaveConfirm"), danger: true })))
      return;
    const res = await leaveTenant(Number(info.id));
    if (res.success) {
      await auth.logout();
      router.push("/login");
    } else {
      setError(res.message || t("tenant.leaveFailed"));
    }
  };

  const remove = async () => {
    if (!info || deleteConfirm.trim() !== info.name) return;
    setDeleting(true);
    const res = await deleteTenant(Number(info.id));
    setDeleting(false);
    if (res.success) {
      setDeleteOpen(false);
      await auth.refreshMe();
      router.push("/platform");
    } else {
      setError(res.message || t("tenant.deleteFailed"));
    }
  };

  const statusText = (status?: string) =>
    status === "active" ? t("tenant.statusActive")
    : status === "inactive" ? t("tenant.statusInactive")
    : status === "suspended" ? t("tenant.statusSuspended")
    : t("tenant.statusUnknown");

  const usage = info?.storage_quota
    ? Math.min(Math.round(((info.storage_used || 0) / info.storage_quota) * 10000) / 100, 100)
    : 0;

  if (loading) {
    return <Loading label={t("tenant.loading")} />;
  }
  if (error && !info) {
    return (
      <Notice
        tone="error"
        action={
          <button type="button" className="btn btn-outline btn-sm" onClick={() => void load()}>
            {t("common.retry")}
          </button>
        }
      >
        {error}
      </Notice>
    );
  }
  if (!info) return null;

  return (
    <ConsolePage size="form">
    <div className="flex flex-col gap-8">
      <div className="flex flex-col divide-y divide-hairline">
        <InfoRow label={t("tenant.id")} desc={t("tenant.idDesc")} value={String(info.id)} />
        <InfoRow label={t("tenant.name")} desc={t("tenant.nameDesc")}>
          {editingName ? (
            <div className="flex items-center gap-2">
              <input
                id="tenant-name"
                aria-label={t("tenant.name")}
                className="input h-9 w-[240px]"
                maxLength={TENANT_NAME_MAX_LENGTH}
                placeholder={t("tnp.namePh")}
                value={nameDraft}
                autoFocus
                onChange={(e) => setNameDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") void saveName();
                  if (e.key === "Escape") setEditingName(false);
                }}
              />
              <button className="btn btn-primary btn-sm" disabled={savingName} onClick={() => void saveName()}>
                {t("common.save")}
              </button>
              <button className="btn btn-outline btn-sm" onClick={() => setEditingName(false)}>{t("common.cancel")}</button>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <span className="caption text-body">{info.name || "-"}</span>
              {canEditTenant && (
                <button className="btn btn-tertiary btn-sm" onClick={() => { setNameDraft(info.name); setEditingName(true); }}>
                  {t("common.edit")}
                </button>
              )}
            </div>
          )}
        </InfoRow>
        <InfoRow label={t("tenant.description")} desc={t("tenant.descriptionDesc")}>
          {editingDesc ? (
            <div className="flex flex-col items-end gap-2">
              <textarea
                id="tenant-description"
                aria-label={t("tenant.description")}
                className="input h-auto min-h-[64px] w-[320px]"
                value={descDraft}
                autoFocus
                onChange={(e) => setDescDraft(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Escape") setEditingDesc(false);
                  if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) void saveDesc();
                }}
              />
              <div className="flex gap-2">
                <button className="btn btn-primary btn-sm" disabled={savingDesc} onClick={() => void saveDesc()}>
                  {t("common.save")}
                </button>
                <button className="btn btn-outline btn-sm" onClick={() => setEditingDesc(false)}>{t("common.cancel")}</button>
              </div>
            </div>
          ) : (
            <div className="flex items-center gap-2">
              <span className="caption max-w-[320px] text-body">{info.description || t("tenant.descriptionEmpty")}</span>
              {canEditTenant && (
                <button className="btn btn-tertiary btn-sm" onClick={() => { setDescDraft(info.description || ""); setEditingDesc(true); }}>
                  {t("common.edit")}
                </button>
              )}
            </div>
          )}
        </InfoRow>
        <InfoRow label={t("tenant.status")} desc={t("tenant.statusDesc")}>
          <span className={`badge-pill ${info.status === "active" ? "text-success" : "text-muted"}`}>
            {statusText(info.status)}
          </span>
        </InfoRow>
        <InfoRow label={t("tenant.createdAt")} desc={t("tenant.createdAtDesc")}>
          <span className="caption text-body">
            {info.created_at
              ? formatDateTime(info.created_at, locale)
              : "-"}
          </span>
        </InfoRow>
        {isTenantAdmin && activeTenantMatch && (
          <InfoRow label={t("tenant.mcpAccess")} desc={t("tenant.mcpAccessDesc")}>
            <Toggle
              checked={info.mcp_member_kb_access === true}
              disabled={savingMCP}
              label={t("tenant.mcpAccess")}
              onChange={(v) => void saveMCP(v)}
            />
          </InfoRow>
        )}
        {info.storage_quota !== undefined && (
          <>
            <InfoRow label={t("tenant.storage")} desc={t("tenant.storageDesc")}>
              <span className="caption text-body">{formatBytes(info.storage_quota)}</span>
            </InfoRow>
            <InfoRow label={t("tenant.storageUsed")} desc={t("tenant.storageUsedDesc")}>
              <span className="caption text-body">{formatBytes(info.storage_used || 0)}</span>
            </InfoRow>
            <InfoRow label={t("tenant.storageUsage")} desc={t("tenant.storageUsageDesc")}>
              <div className="flex w-[240px] items-center gap-3">
                <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface-strong">
                  <div
                    className={`h-full rounded-full ${usage > 80 ? "bg-error" : "bg-success"}`}
                    style={{ width: `${usage}%` }}
                  />
                </div>
                <span className="caption text-muted">{usage}%</span>
              </div>
            </InfoRow>
          </>
        )}
      </div>

      {error && <Notice tone="error">{error}</Notice>}

      {activeTenantMatch && canLeave && (
        <DangerZone
          title={t("tenant.leaveTitle")}
          desc={t("tenant.leaveDesc")}
          cta={t("tenant.leaveCta")}
          onClick={() => void leave()}
        />
      )}
      {canDelete && (
        <DangerZone
          title={t("tenant.deleteTitle")}
          desc={t("tenant.deleteDesc")}
          cta={t("tenant.deleteCta")}
          variant="danger"
          onClick={() => { setDeleteConfirm(""); setDeleteOpen(true); }}
        />
      )}

      <Modal open={deleteOpen} title={t("tenant.deleteConfirmTitle")} onClose={() => setDeleteOpen(false)} width="w-[440px]">
        <div className="flex flex-col gap-3">
          <p className="body-sm text-body">{t("tenant.deleteConfirmBody").replace("{name}", info.name)}</p>
          <p className="caption text-muted">
            {t("tenant.deleteConfirmHint").replace("{name}", info.name)}
          </p>
          <input
            id="tenant-delete-confirm"
            aria-label={t("tenant.deleteConfirmTitle")}
            className="input"
            value={deleteConfirm}
            placeholder={info.name}
            onChange={(e) => setDeleteConfirm(e.target.value)}
          />
          <div className="mt-2 flex justify-end gap-2">
            <button className="btn btn-outline btn-sm" disabled={deleting} onClick={() => setDeleteOpen(false)}>
              {t("common.cancel")}
            </button>
            <button
              className="btn btn-danger btn-sm"
              disabled={deleting || deleteConfirm.trim() !== info.name}
              onClick={() => void remove()}
            >
              {t("tenant.deleteCta")}
            </button>
          </div>
        </div>
      </Modal>
    </div>
    </ConsolePage>
  );
}



function DangerZone({ title, desc, cta, onClick, variant }: {
  title: string;
  desc: string;
  cta: string;
  onClick: () => void;
  variant?: "danger";
}) {
  return (
    <div className={`card flex items-center justify-between gap-6 border p-5 ${
      variant === "danger" ? "border-error/30" : "border-hairline-strong"
    }`}>
      <div className="min-w-0">
        <div className="title-sm">{title}</div>
        <p className="caption mt-1 text-muted">{desc}</p>
      </div>
      <button
        type="button"
        className={`btn btn-sm shrink-0 ${variant === "danger" ? "btn-danger" : "btn-outline"}`}
        onClick={onClick}
      >
        {cta}
      </button>
    </div>
  );
}
