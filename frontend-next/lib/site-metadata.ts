/* Site-wide SEO and link-preview metadata (Open Graph, Twitter cards).
 *
 * Facebook, Zalo, Telegram, Messenger, Slack, X… build the preview card from
 * og:* / twitter:* tags and need ABSOLUTE image URLs, so every page shares
 * one metadataBase. The public pages are statically rendered, so the origin
 * is read at build time: WERAG_SITE_URL (Docker build arg, set from
 * FRONTEND_BASE_URL in docker-compose.yml), else the production domain. */

import type { Metadata } from "next";

export const SITE_NAME = "weRAG";
export const SITE_TITLE = "weRAG — Trợ lý pháp luật";
export const SITE_DESCRIPTION =
  "Hỏi đáp pháp luật bằng tiếng Việt: weRAG tra cứu văn bản pháp luật và tài liệu của bạn, trả lời kèm điều khoản gốc để đối chiếu. Dành cho cá nhân, đội nhóm và tổ chức.";

const DEFAULT_SITE_URL = "https://ai.hypersofts.vn";

/** The public origin links and preview images are built from. */
export function siteUrl(): URL {
  const raw = (process.env.WERAG_SITE_URL || process.env.FRONTEND_BASE_URL || "").trim();
  try {
    if (raw) return new URL(raw.replace(/\/+$/, "") + "/");
  } catch {
    /* malformed value: fall back to the production domain */
  }
  return new URL(DEFAULT_SITE_URL + "/");
}

/* 1200×630 (1.91:1) — the size every platform shows as a large card.
 * Source: scripts/og-image/og.html, rendered with headless Chromium. */
export const OG_IMAGE = {
  url: "/og-image.png",
  width: 1200,
  height: 630,
  type: "image/png",
  alt: "weRAG — Hỏi đáp pháp luật, có nguồn để đối chiếu",
};

/** Defaults for every route (root layout). */
export const rootMetadata: Metadata = {
  metadataBase: siteUrl(),
  title: SITE_TITLE,
  description: SITE_DESCRIPTION,
  applicationName: SITE_NAME,
  keywords: [
    "trợ lý pháp luật",
    "hỏi đáp pháp luật",
    "tra cứu văn bản pháp luật",
    "văn bản quy phạm pháp luật",
    "AI pháp luật",
    "trích dẫn điều khoản",
    "weRAG",
  ],
  openGraph: {
    type: "website",
    siteName: SITE_NAME,
    locale: "vi_VN",
    title: SITE_TITLE,
    description: SITE_DESCRIPTION,
    images: [OG_IMAGE],
  },
  twitter: {
    card: "summary_large_image",
    title: SITE_TITLE,
    description: SITE_DESCRIPTION,
    images: [OG_IMAGE.url],
  },
  formatDetection: { telephone: false, email: false, address: false },
  icons: {
    /* Both files are in public/ (copied from the app icon files) — the
     * metadata points at assets that really exist, so the favicon never
     * 404s on any page. */
    icon: "/icon.svg",
    apple: "/icon.png",
  },
};

/** Full metadata for one public page. Next replaces (not merges) a parent's
 * openGraph/twitter objects, so a page that set only a title would share
 * the home page's card text; this keeps title, description, URL and image
 * together per page. */
export function pageMetadata(opts: { title: string; description: string; path: string }): Metadata {
  const { title, description, path } = opts;
  return {
    title,
    description,
    alternates: { canonical: path },
    openGraph: {
      type: "website",
      siteName: SITE_NAME,
      locale: "vi_VN",
      url: path,
      title,
      description,
      images: [OG_IMAGE],
    },
    twitter: { card: "summary_large_image", title, description, images: [OG_IMAGE.url] },
  };
}

/** Signed-in / transactional pages: keep them out of search results. */
export const noIndexMetadata: Metadata = {
  robots: { index: false, follow: false },
};
