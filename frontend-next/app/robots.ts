import type { MetadataRoute } from "next";
import { siteUrl } from "@/lib/site-metadata";

/* Public pages are open to crawlers; the signed-in app, embeds, API and
 * one-time links are not. (Cloudflare prepends its managed AI-crawler
 * rules to this file in front of the production domain.) */
export default function robots(): MetadataRoute.Robots {
  const origin = siteUrl().origin;
  return {
    rules: [
      {
        userAgent: "*",
        allow: "/",
        disallow: [
          "/platform/",
          "/embed/",
          "/api/",
          "/files/",
          "/r/",
          "/asr/",
          "/onlyoffice/",
          "/word/",
          "/billing/",
          "/onboarding",
          "/confirm-delete",
          "/confirm-email",
          "/verify-email",
          "/reset-password",
          "/revert-email",
          "/extension-login",
          "/word-login",
          "/oauth/",
        ],
      },
    ],
    sitemap: `${origin}/sitemap.xml`,
    host: origin,
  };
}
