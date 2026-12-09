import type { Metadata } from "next";
import { LegalPage } from "@/components/legal/legal-page";
import { pageMetadata } from "@/lib/site-metadata";

export const metadata: Metadata = pageMetadata({
  title: "Chính sách quyền riêng tư — weRAG",
  description: "weRAG (trang web, ứng dụng và add-in cho Microsoft Word) thu thập, sử dụng và bảo vệ dữ liệu của bạn như thế nào.",
  path: "/chinh-sach-bao-mat",
});

export default function Page() {
  return <LegalPage page="privacy" />;
}
