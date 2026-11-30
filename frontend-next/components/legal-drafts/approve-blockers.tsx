"use client";

/* Why "Duyệt và nạp" cannot be pressed, said in the page (not only in a
 * tooltip): no structure check yet, a check that failed, the blocking
 * warnings of the last check (each with a link to its paragraph), or only
 * the identity choice (header vs catalogue) left, which the approve dialog
 * asks for. Nothing is shown when the draft can be approved. */

import { IconErrorCircleFilled, IconInfoCircleFilled } from "@/components/icons";
import { useT, type LocaleKey } from "@/lib/i18n";
import { approvableStructure, type LegalDraftStructure } from "@/lib/api/legal-drafts";
import { warningMessage, warningTitle } from "./structure-panel";

const MAX_LISTED = 5;

export function ApproveBlockers({
  status,
  structure,
  checking,
  checkError,
  onCheck,
  onGoTo,
  onShowPanel,
}: {
  status: string;
  structure: LegalDraftStructure | null;
  checking: boolean;
  checkError: string;
  onCheck: () => void;
  onGoTo: (index: number) => void;
  onShowPanel: () => void;
}) {
  const { t } = useT();
  if (checking || status === "approved") return null;

  let body: React.ReactNode = null;
  let tone: "error" | "warning" = "error";
  if (status !== "ready" && status !== "reviewing") {
    body = <p>{t("ldraft.block.status", { status: t(`ldraft.status.${status}` as LocaleKey) })}</p>;
  } else if (checkError) {
    body = (
      <>
        <p>{t("ldraft.block.checkFailed", { error: checkError })}</p>
        <button type="button" className="btn btn-outline btn-sm mt-1.5" onClick={onCheck}>
          {t("ldraft.structure.check")}
        </button>
      </>
    );
  } else if (!structure) {
    tone = "warning";
    body = (
      <>
        <p>{t("ldraft.block.needCheck")}</p>
        <button type="button" className="btn btn-outline btn-sm mt-1.5" onClick={onCheck}>
          {t("ldraft.structure.check")}
        </button>
      </>
    );
  } else if (structure.ready_to_approve) {
    return null;
  } else {
    const blocking = (structure.warnings ?? []).filter((w) => w.blocking);
    const identityOnly = approvableStructure(structure);
    if (identityOnly) tone = "warning";
    body = (
      <>
        <p>
          {identityOnly
            ? t("ldraft.block.identityOnly")
            : t("ldraft.block.reasons", { n: structure.blocking })}
        </p>
        <ul className="mt-1.5 flex flex-col gap-1">
          {blocking.slice(0, MAX_LISTED).map((w, i) => (
            <li key={`${w.code}-${i}`} className="text-[12.5px] leading-snug">
              <span className="font-medium text-ink">{warningTitle(w.code, t)}</span>
              {(() => {
                const msg = warningMessage(w, structure.identity, t);
                return msg ? <span className="text-body">: {msg}</span> : null;
              })()}
              {w.paragraph >= 0 && (
                <button
                  type="button"
                  onClick={() => onGoTo(w.paragraph)}
                  className="ml-1.5 rounded-full bg-surface-strong px-1.5 py-0.5 text-[10.5px] tabular-nums text-muted hover:text-ink"
                  title={t("ldraft.structure.goTo")}
                >
                  {t("ldraft.structure.paragraph", { n: w.paragraph + 1 })}
                </button>
              )}
            </li>
          ))}
        </ul>
        {blocking.length > MAX_LISTED && (
          <p className="mt-1 text-[12px] text-muted">{t("ldraft.block.more", { n: blocking.length - MAX_LISTED })}</p>
        )}
        <button type="button" className="btn btn-ghost btn-sm mt-1 -ml-2" onClick={onShowPanel}>
          {t("ldraft.block.showPanel")}
        </button>
      </>
    );
  }

  const Icon = tone === "error" ? IconErrorCircleFilled : IconInfoCircleFilled;
  return (
    <div
      role="status"
      className={`hairline-b flex items-start gap-2 px-4 py-2 text-[13px] ${
        tone === "error" ? "bg-error-surface" : "bg-warning-surface"
      }`}
    >
      <Icon className={`mt-[2px] h-4 w-4 shrink-0 ${tone === "error" ? "text-error" : "text-warning"}`} />
      <div className="min-w-0 flex-1 text-body">
        <p className="font-semibold text-ink">{t("ldraft.block.title")}</p>
        {body}
      </div>
    </div>
  );
}
