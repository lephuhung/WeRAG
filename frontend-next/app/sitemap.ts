import type { MetadataRoute } from "next";
import { siteUrl } from "@/lib/site-metadata";

/* Public, indexable pages only (see app/robots.ts for what is excluded). */
export default function sitemap(): MetadataRoute.Sitemap {
  const origin = siteUrl().origin;
  const pages: { path: string; priority: number; changeFrequency: "weekly" | "monthly" | "yearly" }[] = [
    { path: "/", priority: 1, changeFrequency: "weekly" },
    { path: "/register", priority: 0.8, changeFrequency: "monthly" },
    { path: "/login", priority: 0.5, changeFrequency: "yearly" },
    { path: "/ho-tro", priority: 0.6, changeFrequency: "monthly" },
    { path: "/dieu-khoan", priority: 0.3, changeFrequency: "yearly" },
    { path: "/chinh-sach-bao-mat", priority: 0.3, changeFrequency: "yearly" },
  ];
  return pages.map((p) => ({
    url: `${origin}${p.path === "/" ? "/" : p.path}`,
    changeFrequency: p.changeFrequency,
    priority: p.priority,
  }));
}
