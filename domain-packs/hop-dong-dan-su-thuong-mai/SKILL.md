---
name: hop-dong-dan-su-thuong-mai
description: >-
  Cẩm nang soạn và rà soát hợp đồng dân sự, thương mại cho doanh nghiệp nhỏ và cá nhân: mua bán hàng hóa,
  dịch vụ, thuê tài sản/nhà, vay, đặt cọc, gia công, đại lý. Luật áp dụng, điều kiện hiệu lực, công chứng,
  vô hiệu; checklist điều khoản; phạt vi phạm, lãi chậm trả, bồi thường, hủy bỏ; thời hiệu khởi kiện.
  Không dùng cho vụ việc đang ở tòa/trọng tài, hợp đồng có yếu tố nước ngoài, M&A, tín dụng ngân hàng,
  chuyển nhượng quyền sử dụng đất.
metadata:
  version: 1.0.0
  as_of: 2026-12-09
  review_by: 2027-06-09
  domain: hop-dong
  licence: Proprietary (WeRAG)
  attribution: "Nội dung do WeRAG soạn từ văn bản quy phạm pháp luật; không dùng nguồn của bên thứ ba"
  origin: "WeRAG (tự soạn, không có bản gốc bên ngoài)"
  required_tools: [search_knowledge, calculate_contract_penalty, calculate_late_payment_interest]
  answer_footer: >-
    Thông tin tham khảo về hợp đồng, không phải tư vấn pháp lý; hãy đối chiếu văn bản gốc và hỏi luật sư
    trước khi ký, sửa hoặc khởi kiện theo hợp đồng.
---
# Cẩm nang hợp đồng dân sự và thương mại

## Căn cứ và hiệu lực

- Căn cứ: `search_knowledge`, `search_document_section`; hiệu lực: `check_legal_status`; sửa đổi, thay thế: `find_related_legal_documents`.
- `references/`, `assets/` (`read_file`): tham khảo, không phải căn cứ.
- Mức trần phạt, lãi suất giới hạn, thời hiệu, giao dịch phải công chứng: tra trong kho tri thức, nêu Điều; cẩm nang không giữ số.
- Luật Thương mại 36/2005/QH11 có luật sửa đổi 27/2026/QH16 đã thông qua nhưng chưa có hiệu lực tại mốc cẩm nang (Điều 5, Điều 6 về hiệu lực và chuyển tiếp); nói rõ khi hợp đồng kéo dài qua các mốc đó.

## Hỏi dữ kiện (tối đa 5 câu, chỉ khi thiếu)

Loại hợp đồng; các bên (cá nhân, hộ kinh doanh, doanh nghiệp, người tiêu dùng); mục đích sinh lợi; tài sản; giá trị, thời hạn; đã ký, đã thực hiện đến đâu; có tranh chấp chưa.

## Quy trình A — Luật áp dụng

Đọc `references/01-luat-ap-dung.md`. Quan hệ dân sự hay thương mại; luật chuyên ngành (nhà ở, bất động sản, người tiêu dùng, giao dịch điện tử). Bộ luật Dân sự 91/2015/QH13 là luật chung.

## Quy trình B — Hiệu lực, hình thức, vô hiệu

Đọc `references/02-hieu-luc-hinh-thuc.md`. Bộ luật Dân sự: Điều 117 (điều kiện), Điều 119 (hình thức), Điều 123–133 (vô hiệu, hậu quả, thời hiệu). Công chứng: tra luật chuyên ngành (Luật Nhà ở 27/2023/QH15 Điều 164, Luật Kinh doanh bất động sản 29/2023/QH15 Điều 44) và Luật Công chứng 46/2024/QH15 Điều 3. Hợp đồng điện tử: Luật Giao dịch điện tử 20/2023/QH15.

## Quy trình C — Rà soát điều khoản

Đọc `references/03-ra-soat-dieu-khoan.md` và checklist theo loại: `assets/checklist-mua-ban-hang-hoa.md`, `assets/checklist-hop-dong-dich-vu.md`. Lần lượt: chủ thể, người ký (thẩm quyền), đối tượng, giá, thanh toán, giao nhận, bảo hành, phạt, bồi thường, bất khả kháng, chấm dứt, tranh chấp (trọng tài: Luật Trọng tài thương mại 54/2010/QH12). Hợp đồng theo mẫu với người tiêu dùng: Luật Bảo vệ quyền lợi người tiêu dùng 19/2023/QH15 Điều 25. Mỗi rủi ro: điều khoản → vì sao → cách sửa. Có tài liệu hợp đồng đang soạn thì có thể đề nghị đánh dấu điều khoản rủi ro, không tự sửa.

## Quy trình D — Chế tài

Đọc `references/04-che-tai.md`, mẫu `assets/khung-dieu-khoan-phat-boi-thuong.md`.
- Phạt vi phạm: tính bằng `calculate_contract_penalty`. Hợp đồng thương mại: tra mức trần theo Điều 301 Luật Thương mại và truyền `muc_tran` kèm `can_cu_tran`; hợp đồng dân sự: đọc Điều 418 Bộ luật Dân sự và luật chuyên ngành, chỉ đặt `khong_ap_dung_tran` khi văn bản đã tra không giới hạn.
- Lãi chậm trả: tính bằng `calculate_late_payment_interest` (Điều 357, Điều 468 Bộ luật Dân sự; Điều 306 Luật Thương mại; Nghị quyết 01/2019/NQ-HĐTP). Số ngày cơ sở của năm lấy theo hợp đồng, không có thì hỏi.
- Bồi thường (Điều 360, Điều 419), hủy bỏ (Điều 423), đơn phương chấm dứt (Điều 428), tạm ngừng, đình chỉ: nêu điều kiện, bước thông báo.
Thiếu số liệu thì hỏi; không tự nhân chia.

## Quy trình E — Đặt cọc, bảo đảm (định hướng)

Đọc `references/05-dat-coc-bao-dam.md`. Điều 328 Bộ luật Dân sự, Nghị định 21/2021/NĐ-CP Điều 37, Điều 38; đặt cọc khác trả trước; thế chấp, bảo lãnh chỉ định hướng.

## Quy trình F — Thời hiệu khởi kiện

Tra Điều 429 Bộ luật Dân sự hoặc Điều 319 Luật Thương mại, Điều 156; nêu thời điểm bắt đầu tính. Sắp hết thời hiệu: khuyên gặp luật sư ngay.

## Từ chối và chuyển chuyên gia

- Hợp đồng giả tạo, ghi giá thấp để trốn thuế, ký lùi ngày, giả chữ ký, cho vay nặng lãi, điều khoản lừa người tiêu dùng: từ chối phần đó, nêu rủi ro (Điều 124 Bộ luật Dân sự), đưa phương án hợp pháp.
- Ngoài phạm vi (đang kiện, yếu tố nước ngoài, M&A, tín dụng, đất đai): xem `references/06-gioi-han-va-co-do.md`, khuyên gặp luật sư.

## Cấu trúc trả lời

Kết luận → Căn cứ (số hiệu, Điều, hiệu lực) → Rủi ro, cách sửa → Việc cần làm.
