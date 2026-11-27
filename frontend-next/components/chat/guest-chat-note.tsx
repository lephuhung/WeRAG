/* Shown in a guest's chat (signed in, no organization): the assistants read
 * public legal documents plus the guest's own uploads and documents, within
 * its usage package; an organization adds its own knowledge bases — with a
 * link to create one where this deployment allows it, otherwise a pointer to
 * ask for an invitation. */
"use client";

import Link from "next/link";
import { useAuth } from "@/lib/auth";
import { useT } from "@/lib/i18n";

export function GuestChatNote({ className = "" }: { className?: string }) {
  const { t } = useT();
  const { canCreateTenant, personalSpace } = useAuth();
  /* A member in "Cá nhân": they do belong to an organization; say where its
   * documents are instead. */
  if (personalSpace) {
    return (
      <p role="note" className={`caption text-center leading-relaxed text-muted ${className}`}>
        {t("space.personalNote")}
      </p>
    );
  }
  return (
    <p role="note" className={`caption text-center leading-relaxed text-muted ${className}`}>
      {t("guest.note")}{" "}
      {canCreateTenant ? (
        <>
          {t("guest.unlock")}{" "}
          <Link href="/onboarding/workspace" className="font-medium text-ink underline underline-offset-2">
            {t("guest.createOrg")}
          </Link>
        </>
      ) : (
        t("guest.askInvite")
      )}
    </p>
  );
}
