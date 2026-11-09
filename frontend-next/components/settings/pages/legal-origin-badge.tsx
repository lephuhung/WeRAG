"use client";

/* "Trung ương" badge on a catalogue row the upstream (central) server
 * manages: the nightly sync copies it here and it is read-only. Local rows
 * (and servers without an upstream) show nothing. */

import { useT } from "@/lib/i18n";

export function isUpstream(doc: { origin?: string } | null | undefined): boolean {
  return doc?.origin === "upstream";
}

export function UpstreamBadge({
  doc,
  className = "",
}: {
  doc: { origin?: string } | null | undefined;
  className?: string;
}) {
  const { t } = useT();
  if (!isUpstream(doc)) return null;
  return (
    <span
      className={`badge-pill badge-neutral inline-block whitespace-nowrap text-[10px] ${className}`}
      title={t("lrev.upstream.hint")}
    >
      {t("lrev.upstream.badge")}
    </span>
  );
}
