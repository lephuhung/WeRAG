import type { Metadata } from "next";
import { LegalPage } from "@/components/legal/legal-page";
import { pageMetadata } from "@/lib/site-metadata";

export const metadata: Metadata = pageMetadata({
  title: "Hỗ trợ — weRAG",
  description: "Cài và đăng nhập add-in weRAG cho Microsoft Word, câu hỏi thường gặp và email liên hệ hỗ trợ.",
  path: "/ho-tro",
});

export default function Page() {
  return <LegalPage page="support" />;
}
