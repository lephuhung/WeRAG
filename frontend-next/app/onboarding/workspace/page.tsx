"use client";

import Link from "next/link";
import { useRouter, useSearchParams } from "next/navigation";
import { Suspense, useState } from "react";
import { resolveOptionalNextPath } from "@/lib/safe-next";
import { apiPost, setPersonalSpaceSelected } from "@/lib/api-client";
import { Orb } from "@/components/orb";
import { useT } from "@/lib/i18n";
import { tenantNameErrorKey } from "@/lib/tenant-name";
import { userErrorMessage } from "@/lib/user-error";

function WorkspaceOnboardingForm() {
  const router = useRouter();
  /* A Tổ chức plan picked on the pricing table: the shop opens on it once
   * the organization exists. */
  const rawNext = useSearchParams().get("next");
  const next = resolveOptionalNextPath(rawNext);
  const { t } = useT();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim()) return;
    setBusy(true);
    setError(null);
    try {
      // POST /api/v1/tenants — caller becomes Owner (see tenant/index.ts createTenant).
      const res = await apiPost<{ success: boolean; data?: { id: number }; message?: string }>(
        `/api/v1/tenants`,
        { name: name.trim(), description: description.trim() || undefined },
      );
      if (!res.success) throw new Error(res.message ?? t("onb.failed"));
      const tid = res.data?.id;
      if (tid) {
        try {
          localStorage.setItem("weknora_selected_tenant_id", String(tid));
        } catch {
          /* ignore */
        }
        // open the new organization, not "Cá nhân"
        setPersonalSpaceSelected(false);
      }
      router.push(next || "/platform/knowledge-bases");
    } catch (err) {
      const nameKey = tenantNameErrorKey(err);
      setError(nameKey ? t(nameKey) : userErrorMessage(err, t, "onb.failed"));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="relative flex min-h-screen items-center justify-center overflow-hidden bg-canvas px-6">
      <Orb color="sky" size={560} className="-top-48 left-1/2 -translate-x-1/2" />
      <div className="relative w-full max-w-[480px]">
        <div className="display-lg mb-2 text-center">{t("onb.title")}</div>
        <p className="body-sm mb-10 text-center text-muted">
          {t("onb.subtitle")}
        </p>
        <form className="card p-6 sm:p-8" onSubmit={submit}>
          <label className="mb-5 block">
            <span className="caption mb-1.5 block text-muted">{t("tnp.name")}</span>
            <input
              className="input"
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder={t("tnp.namePh")}
              maxLength={255}
            />
          </label>
          <label className="mb-6 block">
            <span className="caption mb-1.5 block text-muted">{t("tnp.desc")}</span>
            <input
              className="input"
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              placeholder={t("onb.descPh")}
            />
          </label>
          {error && <p className="body-sm mb-4 text-error">{error}</p>}
          <button type="submit" className="btn btn-primary w-full" disabled={busy || !name.trim()}>
            {busy ? t("onb.creating") : t("tnp.create")}
          </button>
        </form>
        {/* without an organization the account is a Guest: it still chats
            with the basic assistants, on public knowledge and its own files */}
        <p className="caption mt-5 text-center">
          <Link href="/platform/creatChat" className="text-muted underline underline-offset-2 hover:text-ink">
            {t("guest.onboardingSkip")}
          </Link>
        </p>
      </div>
    </div>
  );
}

export default function WorkspaceOnboarding() {
  return (
    <Suspense>
      <WorkspaceOnboardingForm />
    </Suspense>
  );
}
