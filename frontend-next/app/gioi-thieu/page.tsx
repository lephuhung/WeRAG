import type { Metadata } from "next";
import { Landing } from "./landing";
import { pageMetadata, siteUrl, SITE_DESCRIPTION, SITE_NAME, SITE_TITLE } from "@/lib/site-metadata";

/* "/" re-exports this page, so both URLs point search engines at "/". */
export const metadata: Metadata = pageMetadata({
  title: SITE_TITLE,
  description: SITE_DESCRIPTION,
  path: "/",
});

/* schema.org description for search results (WebSite + the app itself). */
const origin = siteUrl().origin;
const JSON_LD = {
  "@context": "https://schema.org",
  "@graph": [
    { "@type": "WebSite", name: SITE_NAME, url: `${origin}/`, inLanguage: "vi-VN" },
    {
      "@type": "SoftwareApplication",
      name: SITE_NAME,
      url: `${origin}/`,
      applicationCategory: "BusinessApplication",
      operatingSystem: "Web",
      inLanguage: "vi-VN",
      description: SITE_DESCRIPTION,
      image: `${origin}/og-image.png`,
    },
  ],
};

export default function MarketingLandingPage() {
  return (
    <>
      <script
        type="application/ld+json"
        dangerouslySetInnerHTML={{ __html: JSON.stringify(JSON_LD).replace(/</g, "\\u003c") }}
      />
      <Landing />
    </>
  );
}
