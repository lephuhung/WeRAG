"use client";

/* A document of the upstream (central) legal store, read THROUGH THIS
 * SERVER (GET /api/v1/upstream/documents/:id). Sibling of DocPanel with the
 * same look: DocPanel is bound to local KnowledgeDoc rows and local APIs
 * (chunks list, preview, download, processing trace) that cannot resolve a
 * "tw-" id. Opens at the cited passage (chunk id + a few neighbours), then
 * offers the full text page by page (offset/limit, next_offset). */

import { useCallback, useEffect, useRef, useState } from "react";
import { SlidePanel, SlidePanelHeader } from "@/components/slide-panel";
import { Markdown } from "@/components/markdown";
import { IconDoc, IconExternal, IconRefresh } from "@/components/icons";
import { UpstreamOriginBadge } from "@/components/chat/upstream-badge";
import { ApiError } from "@/lib/api-client";
import {
  getUpstreamDocument,
  isUpstreamId,
  safeHttpUrl,
  type UpstreamChunkRow,
  type UpstreamDocumentSummary,
  type UpstreamDocumentView,
} from "@/lib/api/upstream";
import { formatDate } from "@/lib/datetime";
import { useT, type LocaleKey } from "@/lib/i18n";

/** What the chat knows about the passage before the panel loads it. */
export type UpstreamDocTarget = {
  /** Cited chunk id ("tw-…"), when known: the panel opens there. */
  chunkId?: string;
  /** Document (knowledge) id ("tw-…"): needed for the full text. */
  knowledgeId?: string;
  title?: string;
  knowledgeBaseName?: string;
  legalCite?: string;
  sourceUrl?: string;
};

const FOCUS_CONTEXT = 2;
/** Room left above the cited passage when it is scrolled into view (px). */
const FOCUS_SCROLL_OFFSET = 12;
const PAGE_SIZE = 20;

type Mode = "focus" | "full";
type LoadError = { key: LocaleKey; detail?: string; retry: boolean };

function errorOf(e: unknown): LoadError {
  const status = e instanceof ApiError ? e.status : 0;
  if (status === 503 || status === 0 || status >= 500)
    return { key: "upstream.doc.unavailable", retry: true };
  if (status === 404) return { key: "upstream.doc.notFound", retry: false };
  if (status === 403) return { key: "upstream.doc.forbidden", retry: false };
  return { key: "upstream.doc.loadFailed", detail: e instanceof Error ? e.message : String(e), retry: true };
}

export function UpstreamDocumentPanel({
  target,
  onClose,
}: {
  target: UpstreamDocTarget | null;
  onClose: () => void;
}) {
  const { t } = useT();
  const [mode, setMode] = useState<Mode>(() => (isUpstreamId(target?.chunkId) ? "focus" : "full"));
  const [doc, setDoc] = useState<UpstreamDocumentSummary | null>(null);
  const [rows, setRows] = useState<UpstreamChunkRow[]>([]);
  const [total, setTotal] = useState<number | null>(null);
  const [nextOffset, setNextOffset] = useState<number | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<LoadError | null>(null);
  const [readError, setReadError] = useState<string | null>(null);
  const [nonce, setNonce] = useState(0);
  const reqRef = useRef(0);
  const scrollRef = useRef<HTMLDivElement>(null);
  const focusRef = useRef<HTMLDivElement>(null);
  // the reference whose cited passage was already brought into view: once
  // per opened reference, not on every render or "load more"
  const scrolledForRef = useRef<UpstreamDocTarget | null>(null);

  const chunkId = isUpstreamId(target?.chunkId) ? target?.chunkId : undefined;
  const knowledgeId = isUpstreamId(target?.knowledgeId) ? target?.knowledgeId : undefined;
  const docId = doc?.knowledge_id && isUpstreamId(doc.knowledge_id) ? doc.knowledge_id : knowledgeId;

  // A new target starts at its cited passage (or at the top without one):
  // reset during render so no effect ever runs with the previous document.
  const targetKey = `${chunkId ?? ""}|${knowledgeId ?? ""}`;
  const [seenKey, setSeenKey] = useState(targetKey);
  if (seenKey !== targetKey) {
    setSeenKey(targetKey);
    setMode(chunkId ? "focus" : "full");
    setDoc(null);
    setRows([]);
    setTotal(null);
    setNextOffset(null);
    setError(null);
    setReadError(null);
  }
  const activeId = mode === "focus" ? chunkId : docId;

  const apply = (view: UpstreamDocumentView, append: boolean) => {
    if (view.document) setDoc(view.document);
    const data = view.data ?? {};
    const got = Array.isArray(data.chunks) ? data.chunks : [];
    setRows((prev) => (append ? [...prev, ...got] : got));
    setTotal(typeof data.total_chunks === "number" ? data.total_chunks : null);
    setNextOffset(typeof data.next_offset === "number" ? data.next_offset : null);
    setReadError(view.success === false ? view.error || t("upstream.doc.loadFailed") : null);
  };

  const load = useCallback(
    async (opts: { id: string; mode: Mode; offset?: number; append?: boolean }) => {
      const req = ++reqRef.current;
      setLoading(true);
      if (!opts.append) setError(null);
      try {
        const res = await getUpstreamDocument(
          opts.id,
          opts.mode === "focus" ? { context: FOCUS_CONTEXT } : { offset: opts.offset ?? 0, limit: PAGE_SIZE },
        );
        if (req !== reqRef.current) return;
        apply(res.data, Boolean(opts.append));
      } catch (e) {
        if (req !== reqRef.current) return;
        setError(errorOf(e));
      } finally {
        if (req === reqRef.current) setLoading(false);
      }
    },
    // apply only closes over state setters and t
    [t],
  );

  // First page of the current mode (and retries).
  useEffect(() => {
    if (!target || !activeId) return;
    void load({ id: activeId, mode });
    return () => {
      reqRef.current++;
    };
  }, [target, mode, activeId, nonce, load]);

  // The focus page opens with context passages above the cited one: bring
  // the cited passage to the top of the panel's scroll area once it is there.
  useEffect(() => {
    if (!target || mode !== "focus" || scrolledForRef.current === target) return;
    const box = scrollRef.current;
    const el = focusRef.current;
    if (!box || !el) return;
    scrolledForRef.current = target;
    const top = el.getBoundingClientRect().top - box.getBoundingClientRect().top + box.scrollTop;
    box.scrollTop = Math.max(0, top - FOCUS_SCROLL_OFFSET);
  }, [target, mode, rows]);

  const showFull = () => {
    if (!docId) return;
    setRows([]);
    setNextOffset(null);
    setMode("full");
  };

  const loadMore = () => {
    if (!docId || nextOffset === null || loading) return;
    void load({ id: docId, mode: "full", offset: nextOffset, append: true });
  };

  const title = doc?.title || target?.title || t("upstream.doc.untitled");
  const kbName = doc?.knowledge_base_name || target?.knowledgeBaseName || "";
  const sourceUrl =
    safeHttpUrl(target?.sourceUrl) || safeHttpUrl(rows.find((r) => r.source_url)?.source_url);
  const updated = doc?.updated_at ? formatDate(doc.updated_at) : "";
  const noId = target !== null && !chunkId && !knowledgeId;

  return (
    <SlidePanel open={target !== null} onClose={onClose} label={t("upstream.doc.label")} width="w-[560px]">
      <SlidePanelHeader title={title} subtitle={kbName || t("upstream.storeName")} onClose={onClose}>
        <span className="flex h-[36px] w-[30px] shrink-0 items-center justify-center text-primary">
          <IconDoc className="h-6 w-6 stroke-[1.4]" />
        </span>
      </SlidePanelHeader>

      {target && (
        <>
          {/* meta */}
          <div className="flex shrink-0 flex-wrap items-center gap-2 border-b border-hairline px-5 py-3">
            <UpstreamOriginBadge />
            {kbName && <span className="caption truncate text-muted">{kbName}</span>}
            {target.legalCite && mode === "focus" && (
              <span className="badge-pill font-mono">{target.legalCite}</span>
            )}
            <span className="caption ml-auto flex items-center gap-3 whitespace-nowrap text-muted">
              {total !== null && <span>{t("docpanel.chunks", { n: total })}</span>}
              {updated && <span>{updated}</span>}
              {sourceUrl && (
                <a
                  href={sourceUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex items-center gap-1 text-info hover:underline"
                >
                  {t("upstream.doc.openVbpl")}
                  <IconExternal className="h-3 w-3" />
                </a>
              )}
            </span>
          </div>

          <div ref={scrollRef} className="min-h-0 flex-1 overflow-y-auto px-6 py-6">
            <div className="caption-uppercase mb-3 text-muted-soft">
              {mode === "focus" ? t("upstream.doc.citedPassage") : t("upstream.doc.fullText")}
            </div>

            {noId && <p className="caption text-muted">{t("upstream.doc.notFound")}</p>}
            {loading && rows.length === 0 && <p className="caption text-muted">{t("docpanel.loading")}</p>}
            {error && (
              <div className="flex flex-col items-start gap-2 rounded-lg border border-hairline bg-surface-strong/35 px-3.5 py-3">
                <p className="caption text-error">
                  {t(error.key)}
                  {error.detail ? `: ${error.detail}` : ""}
                </p>
                {error.retry && (
                  <button type="button" className="btn btn-outline btn-sm" onClick={() => setNonce((n) => n + 1)}>
                    <IconRefresh className="h-3.5 w-3.5" /> {t("upstream.doc.retry")}
                  </button>
                )}
              </div>
            )}
            {!loading && !error && readError && <p className="caption text-error">{readError}</p>}
            {!loading && !error && !readError && rows.length === 0 && !noId && (
              <p className="caption text-muted">{t("docpanel.noText")}</p>
            )}

            <div className="flex flex-col gap-4">
              {(() => {
                // the first focus row takes the scroll anchor
                let anchored = false;
                return rows.map((r, i) => {
                  const focus = mode === "focus" && (r.role === "focus" || (chunkId && r.chunk_id === chunkId));
                  const anchor = Boolean(focus) && !anchored;
                  if (anchor) anchored = true;
                  return (
                    <div
                      key={r.chunk_id || `${r.chunk_index ?? "c"}-${i}`}
                      ref={anchor ? focusRef : undefined}
                      className={`max-w-[640px] ${focus ? "rounded-md2 border-l-2 border-info bg-info-surface/40 py-1 pl-3" : ""}`}
                    >
                      {r.legal_cite && <div className="caption mb-1 font-medium text-muted">{r.legal_cite}</div>}
                      <Markdown text={r.content ?? ""} />
                    </div>
                  );
                });
              })()}
            </div>

            {!error && (rows.length > 0 || readError) && (
              <div className="mt-8 flex flex-wrap gap-3 border-t border-hairline pt-5">
                {mode === "focus" && docId && (
                  <button type="button" className="btn btn-primary btn-sm" onClick={showFull} disabled={loading}>
                    <IconDoc className="h-3.5 w-3.5" /> {t("upstream.doc.showFull")}
                  </button>
                )}
                {mode === "full" && nextOffset !== null && (
                  <button type="button" className="btn btn-outline btn-sm" onClick={loadMore} disabled={loading}>
                    {loading ? t("docpanel.loading") : t("upstream.doc.loadMore", { shown: rows.length, total: total ?? "?" })}
                  </button>
                )}
              </div>
            )}
          </div>
        </>
      )}
    </SlidePanel>
  );
}
