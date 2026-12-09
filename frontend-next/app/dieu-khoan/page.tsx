import type { Metadata } from "next";
import { LegalPage } from "@/components/legal/legal-page";
import { pageMetadata } from "@/lib/site-metadata";

export const metadata: Metadata = pageMetadata({
  title: "Điều khoản sử dụng — weRAG",
  description: "Điều khoản sử dụng dịch vụ weRAG — trợ lý hỏi đáp và tra cứu văn bản pháp luật có nguồn trích dẫn.",
  path: "/dieu-khoan",
});

export default function Page() {
  return <LegalPage page="terms" />;
}
