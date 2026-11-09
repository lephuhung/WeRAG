"use client";

/* "Trung ương" badge on a passage/document that came from the upstream
 * (central) legal store. Local references render nothing. */

import { useT } from "@/lib/i18n";

export function UpstreamOriginBadge({
  className = "",
  size = "sm",
}: {
  className?: string;
  /** "xs" fits inside a reference chip (pass its background in className). */
  size?: "xs" | "sm";
}) {
  const { t } = useT();
  const skin =
    size === "xs"
      ? "rounded-full px-1.5 text-[9.5px] leading-[14px]"
      : "badge-pill badge-neutral text-[10px]";
  return (
    <span
      className={`inline-block shrink-0 whitespace-nowrap font-semibold ${skin} ${className}`}
      title={t("upstream.storeName")}
    >
      {t("upstream.badge")}
    </span>
  );
}
