"use client";

import { memo, useDeferredValue, useEffect, useMemo, useState } from "react";
import { SlidePanel, SlidePanelHeader } from "@/components/slide-panel";
import { IconDoc } from "@/components/icons";
import { Markdown } from "@/components/markdown";
import { getChunkByIdOnly } from "@/lib/api/knowledge";
import { isUpstreamId, isUpstreamRef, safeHttpUrl } from "@/lib/api/upstream";
import { UpstreamOriginBadge } from "@/components/chat/upstream-badge";
import { copyToClipboard } from "@/lib/clipboard";
import { useT } from "@/lib/i18n";

export type KnowledgeReferenceItem = {
  id?: string;
  content?: string;
  knowledge_title?: string;
  knowledge_id?: string;
  knowledge_base_id?: string;
  knowledge_filename?: string;
  chunk_id?: string;
  chunk_index?: number;
  chunk_type?: string;
  /** Upstream passages: origin "upstream", origin_label, knowledge_base_name,
   * legal_cite, legal_document_id, source_url (internal/agent/act.go). */
  metadata?: Record<string, string>;
  /** "upstream" for a passage of the central legal store. */
  knowledge_source?: string;
  score?: number;
};

function getRefKey(r: KnowledgeReferenceItem, index: number): string {
  return r.chunk_id || r.id || `${r.knowledge_id || "ref"}-${index}`;
}

export const ReferencesDrawer = memo(function ReferencesDrawer({
  open,
  onClose,
  references = [],
  activeKey,
  onOpenUpstream,
}: {
  open: boolean;
  onClose: () => void;
  references?: KnowledgeReferenceItem[];
  activeKey?: string | null;
  /** Opens an upstream passage's document through this server. */
  onOpenUpstream?: (ref: KnowledgeReferenceItem) => void;
}) {
  const { t } = useT();
  const [copied, setCopied] = useState(false);
  const [chunkContentMap, setChunkContentMap] = useState<Record<string, string>>({});
  const [loadingChunkId, setLoadingChunkId] = useState<string | null>(null);

  // The active reference, derived in render: syncing it through an effect
  // rendered the previous reference first and re-rendered mid-slide.
  const currentRef = useMemo(() => {
    if (!references.length) return null;
    let idx = activeKey ? references.findIndex((r, i) => getRefKey(r, i) === activeKey) : 0;
    if (idx === -1) idx = 0;
    return references[idx];
  }, [references, activeKey]);

  // Lazy-load ONLY the selected chunk ID if content is not already present
  const currentChunkId = currentRef ? currentRef.chunk_id || currentRef.id : null;
  const hasEmbeddedContent = Boolean(currentRef?.content && currentRef.content.trim());
  // Upstream ("tw-") ids exist only on the central store: never ask the
  // local chunk API for them.
  const upstream = isUpstreamRef(currentRef);

  useEffect(() => {
    if (!open || !currentChunkId || hasEmbeddedContent || upstream || isUpstreamId(currentChunkId)) return;

    // Already cached
    if (chunkContentMap[currentChunkId] !== undefined) return;

    setLoadingChunkId(currentChunkId);
    let alive = true;

    getChunkByIdOnly(currentChunkId, { includeImageText: true })
      .then((res) => {
        if (!alive) return;
        const raw = res as {
          data?: { content?: string; chunk?: { content?: string } } | string;
          content?: string;
        };
        let content = "";
        if (typeof raw?.data === "string") {
          content = raw.data;
        } else if (raw?.data?.content) {
          content = raw.data.content;
        } else if (raw?.data?.chunk?.content) {
          content = raw.data.chunk.content;
        } else if (raw?.content) {
          content = raw.content;
        }
        setChunkContentMap((prev) => ({ ...prev, [currentChunkId]: content }));
      })
      .catch((err) => {
        if (!alive) return;
        console.warn("[ReferencesDrawer] Failed to fetch chunk content:", currentChunkId, err);
        setChunkContentMap((prev) => ({ ...prev, [currentChunkId]: "" }));
      })
      .finally(() => {
        if (alive) setLoadingChunkId(null);
      });

    return () => {
      alive = false;
    };
  }, [open, currentChunkId, hasEmbeddedContent, upstream, chunkContentMap]);

  const handleCopy = async (text: string) => {
    if (!text) return;
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopied(true);
      setTimeout(() => setCopied(false), 2000);
    }
  };

  const title =
    currentRef?.knowledge_title ||
    currentRef?.knowledge_filename ||
    currentRef?.knowledge_id ||
    t("ui.ref.title");

  const isWeb = currentRef?.chunk_type === "web_search" || Boolean(currentRef?.metadata?.url);
  const webUrl = currentRef?.metadata?.url || (currentRef?.id?.startsWith("http") ? currentRef.id : undefined);

  const kbName = upstream ? currentRef?.metadata?.knowledge_base_name : undefined;
  const legalCite = upstream ? currentRef?.metadata?.legal_cite : undefined;
  const upstreamSourceUrl = upstream ? safeHttpUrl(currentRef?.metadata?.source_url) : undefined;

  const fetchedText = currentChunkId ? chunkContentMap[currentChunkId] : undefined;
  const isLoading = !upstream && currentChunkId === loadingChunkId;
  const contentText = (currentRef?.content || fetchedText || "").trim();
  // Parse the markdown after the open frame paints, so the slide-in starts
  // right away instead of waiting on marked + highlight.js + KaTeX.
  const shownText = useDeferredValue(contentText, "");
  const contentPending = shownText !== contentText;

  const scorePill =
    currentRef?.score !== undefined ? (
      <span className="shrink-0 rounded-md2 bg-success-surface px-2 py-0.5 text-[11.5px] font-semibold text-success">
        {(currentRef.score * 100).toFixed(0)}%
      </span>
    ) : null;

  // The copy / open buttons, shared by the local and upstream meta bars.
  const actionButtons = currentRef ? (
    <>
      {contentText && (
        <button
          type="button"
          onClick={() => handleCopy(contentText)}
          className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-card px-2.5 py-1 text-[12px] text-muted hover:text-ink hover:border-ink/30 transition-colors cursor-pointer"
          title={t("ui.ref.copyContent")}
        >
          {copied ? (
            <>
              <span className="text-success">✓</span>
              <span className="text-success font-medium">{t("ui.copied")}</span>
            </>
          ) : (
            <>
              <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" className="h-3.5 w-3.5">
                <rect x="9" y="9" width="13" height="13" rx="2" ry="2" />
                <path d="M5 15H4a2 2 0 0 1-2-2V4a2 2 0 0 1 2-2h9a2 2 0 0 1 2 2v1" />
              </svg>
              <span>{t("common.copy")}</span>
            </>
          )}
        </button>
      )}

      {isWeb && webUrl && (
        <a
          href={webUrl}
          target="_blank"
          rel="noopener noreferrer"
          className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-card px-2.5 py-1 text-[12px] text-muted hover:text-ink transition-colors"
          title={t("ui.ref.openWebTitle")}
        >
          <span>{t("ui.ref.openWeb")}</span>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="h-3 w-3">
            <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
            <polyline points="15 3 21 3 21 9" />
            <line x1="10" y1="14" x2="21" y2="3" />
          </svg>
        </a>
      )}

      {upstream && onOpenUpstream && (
        <button
          type="button"
          onClick={() => onOpenUpstream(currentRef)}
          className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-card px-2.5 py-1 text-[12px] text-muted hover:text-ink hover:border-ink/30 transition-colors cursor-pointer"
          title={t("upstream.ref.openDocTitle")}
        >
          <span>{t("upstream.ref.openDoc")}</span>
        </button>
      )}

      {!isWeb && !upstream && currentRef.knowledge_base_id && !isUpstreamId(currentRef.knowledge_base_id) && (
        <a
          href={`/platform/knowledge-bases/${currentRef.knowledge_base_id}${
            currentRef.knowledge_id ? `?knowledge_id=${currentRef.knowledge_id}` : ""
          }`}
          target="_blank"
          rel="noopener noreferrer"
          className="flex items-center gap-1 rounded-lg border border-hairline bg-surface-card px-2.5 py-1 text-[12px] text-muted hover:text-ink transition-colors"
          title={t("ui.ref.openInKbTitle")}
        >
          <span>{t("ui.ref.viewFile")}</span>
          <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" className="h-3 w-3">
            <path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6" />
            <polyline points="15 3 21 3 21 9" />
            <line x1="10" y1="14" x2="21" y2="3" />
          </svg>
        </a>
      )}
    </>
  ) : null;

  return (
    <SlidePanel
      open={open}
      onClose={onClose}
      label={t("ui.ref.title")}
      width="w-[540px]"
    >
      <SlidePanelHeader
        title={t("ui.ref.title")}
        subtitle={title}
        onClose={onClose}
      />

      <div className="flex min-h-0 flex-1 flex-col p-5 overflow-y-auto">
        {!currentRef ? (
          <div className="flex flex-col items-center justify-center py-20 text-center text-muted">
            <IconDoc className="h-8 w-8 stroke-[1.4] opacity-50 mb-2" />
            <p className="text-[13.5px] font-medium text-ink">{t("ui.ref.notFound")}</p>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            {/* Meta bar: Tên văn bản + Độ khớp (%) + Nút Copy / Link */}
            {upstream ? (
              // An upstream passage carries a badge and an extra button, so its
              // title gets a row of its own and the badge, score and buttons
              // move to a second row.
              <div className="flex min-w-0 flex-col gap-2 rounded-xl border border-hairline bg-surface-strong/35 px-3.5 py-2.5">
                <div className="flex min-w-0 items-start gap-2">
                  <IconDoc className="mt-0.5 h-4 w-4 shrink-0 text-primary" />
                  <span
                    className="min-w-0 line-clamp-2 break-words text-[13.5px] font-medium text-ink"
                    title={title}
                  >
                    {title}
                  </span>
                </div>
                <div className="flex min-w-0 flex-wrap items-center justify-between gap-x-3 gap-y-2">
                  <div className="flex min-w-0 items-center gap-2">
                    <UpstreamOriginBadge />
                    {scorePill}
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5">
                    {actionButtons}
                  </div>
                </div>
              </div>
            ) : (
            <div className="flex items-center justify-between gap-3 rounded-xl border border-hairline bg-surface-strong/35 px-3.5 py-2.5">
              <div className="flex items-center gap-2 min-w-0">
                <IconDoc className="h-4 w-4 shrink-0 text-primary" />
                <span
                  className="truncate text-[13.5px] font-medium text-ink"
                  title={title}
                >
                  {title}
                </span>
                {scorePill}
              </div>

              <div className="flex items-center gap-1.5 shrink-0">
                {actionButtons}
              </div>
            </div>
            )}

            {upstream && (kbName || legalCite || upstreamSourceUrl) && (
              <div className="-mt-1.5 flex flex-wrap items-center gap-x-3 gap-y-1 px-1 text-[12px] text-muted">
                {kbName && <span className="truncate">{kbName}</span>}
                {legalCite && <span className="font-medium text-body">{legalCite}</span>}
                {upstreamSourceUrl && (
                  <a
                    href={upstreamSourceUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="ml-auto text-info hover:underline"
                  >
                    {t("upstream.doc.openVbpl")}
                  </a>
                )}
              </div>
            )}

            {/* Markdown Content (No outer border box) */}
            <div className="select-text pt-2 text-ink leading-relaxed">
              {isLoading || contentPending ? (
                <div className="flex flex-col items-center justify-center py-16 text-muted text-xs gap-2.5">
                  <svg className="h-5 w-5 animate-spin text-primary" viewBox="0 0 24 24" fill="none">
                    <circle className="opacity-25" cx="12" cy="12" r="10" stroke="currentColor" strokeWidth="3" />
                    <path className="opacity-75" fill="currentColor" d="M4 12a8 8 0 018-8v4a4 4 0 00-4 4H4z" />
                  </svg>
                  <span>{t("ui.ref.loading")}</span>
                </div>
              ) : shownText ? (
                <Markdown text={shownText} />
              ) : (
                <div className="flex flex-col items-center justify-center py-16 text-muted-soft text-xs italic text-center">
                  {t("ui.ref.noContent")}
                </div>
              )}
            </div>
          </div>
        )}
      </div>
    </SlidePanel>
  );
});
