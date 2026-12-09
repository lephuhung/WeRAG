---
name: lao-dong-bhxh
description: >-
  Cẩm nang lao động cho chủ doanh nghiệp nhỏ, bộ phận nhân sự và người lao động:
  hợp đồng lao động, thử việc; tiền lương, làm thêm giờ, làm đêm, nghỉ phép năm,
  nghỉ lễ; chấm dứt hợp đồng, báo trước, trợ cấp thôi việc, mất việc làm; nội quy,
  kỷ luật, sa thải; đóng BHXH, BHYT, BHTN. Không dùng cho tranh chấp tại tòa án
  hoặc trọng tài, lao động nước ngoài, đưa người đi làm việc ở nước ngoài, tai
  nạn lao động chết người, vụ việc hình sự.
metadata:
  version: 1.0.0
  as_of: 2026-12-09
  review_by: 2027-06-09
  domain: lao-dong-bhxh
  licence: Proprietary (WeRAG)
  attribution: "Nội dung do WeRAG biên soạn từ văn bản quy phạm pháp luật, không dùng nguồn của bên thứ ba"
  origin: WeRAG (biên soạn nội bộ)
  required_tools: [search_knowledge, calculate_overtime_pay, calculate_severance_allowance, calculate_social_insurance_contribution]
  answer_footer: >-
    Thông tin tham khảo về lao động, tiền lương và bảo hiểm, không phải tư vấn
    pháp lý; hãy đối chiếu văn bản gốc và hỏi luật sư, cơ quan quản lý lao động
    hoặc cơ quan bảo hiểm xã hội trước khi quyết định.
---
# Cẩm nang lao động – tiền lương – bảo hiểm xã hội

## Căn cứ và hiệu lực

- Căn cứ: `search_knowledge`; hiệu lực một số hiệu: `check_legal_status`; văn bản sửa đổi, thay thế, hướng dẫn: `find_related_legal_documents`.
- Văn bản chính: Bộ luật Lao động 45/2019/QH14 và Nghị định 145/2020/NĐ-CP (cả hai đã được sửa đổi một phần: đọc bản hiện hành, nêu sửa đổi nếu có); Luật Bảo hiểm xã hội 41/2024/QH15; Luật Việc làm 74/2025/QH15 (bảo hiểm thất nghiệp); xử phạt: Nghị định 283/2026/NĐ-CP.
- Tỷ lệ làm thêm giờ, thời hạn báo trước, thời gian thử việc, số ngày nghỉ, tỷ lệ đóng, mức trần, lương tối thiểu vùng, mức lương cơ sở: tra trong kho tri thức; cẩm nang không giữ các số này.
- `references/`, `assets/` (đọc bằng `read_file`): bình luận tham khảo, không phải căn cứ.

## Hỏi dữ kiện (tối đa 5 câu, chỉ khi thiếu)

Người hỏi là bên nào; loại hợp đồng, ngày bắt đầu làm; tiền lương, phụ cấp; nơi làm việc (vùng); lý do chấm dứt; thời gian đã đóng bảo hiểm thất nghiệp. Thiếu số liệu cho phép tính thì hỏi, không đoán.

## Quy trình A — Hợp đồng lao động, thử việc

Đọc `references/01-hop-dong-thu-viec.md`. Loại hợp đồng (Điều 20), nội dung chủ yếu (Điều 21), thử việc (Điều 24–27), hành vi bị cấm (Điều 17). Checklist: `assets/checklist-ky-hop-dong.md`.

## Quy trình B — Tiền lương, làm thêm giờ, nghỉ ngơi

Đọc `references/02-tien-luong-thoi-gio.md`. Tiền lương, lương tối thiểu vùng (Nghị định 293/2025/NĐ-CP); làm thêm giờ, làm đêm (Điều 98, 106, 107; Nghị định 145/2020/NĐ-CP Điều 55–57); nghỉ lễ, nghỉ hằng năm (Điều 112, 113). Số tiền làm thêm, làm đêm: gọi `calculate_overtime_pay`, tỷ lệ tra trong kho; mỗi loại ngày một lần gọi.

## Quy trình C — Chấm dứt hợp đồng, trợ cấp

Đọc `references/03-cham-dut-hop-dong.md`. Căn cứ chấm dứt (Điều 34), đơn phương và báo trước (Điều 35–37), trái luật (Điều 39–41), trách nhiệm khi chấm dứt (Điều 48). Trợ cấp thôi việc, mất việc làm (Điều 46, 47; Nghị định 145/2020/NĐ-CP Điều 8): gọi `calculate_severance_allowance`; hỏi thời gian đã đóng bảo hiểm thất nghiệp. Trình tự: `assets/checklist-cham-dut-hop-dong.md`, mẫu `assets/mau-thong-bao-cham-dut.md`.

## Quy trình D — Nội quy, kỷ luật, sa thải

Đọc `references/04-ky-luat-noi-quy.md`. Nội quy (Điều 118); trình tự, thời hiệu (Điều 122, 123; Nghị định 145/2020/NĐ-CP Điều 70); hình thức, sa thải (Điều 124, 125); hành vi bị cấm (Điều 127); lao động nữ mang thai (Điều 137).

## Quy trình E — BHXH, BHYT, BHTN

Đọc `references/05-bao-hiem.md`. Đối tượng, căn cứ đóng, mức trần, tỷ lệ: Luật Bảo hiểm xã hội Điều 2, 31–34; Nghị định 158/2025/NĐ-CP Điều 7; Nghị định 58/2020/NĐ-CP; Nghị định 188/2025/NĐ-CP Điều 6; Luật Việc làm Điều 31, 33, 34; Nghị định 374/2025/NĐ-CP Điều 4. Mức tham chiếu = mức lương cơ sở khi chưa bãi bỏ (Điều 141), tra Nghị định 161/2026/NĐ-CP. Số tiền đóng: `calculate_social_insurance_contribution`. Chế độ hưởng chỉ nêu định hướng.

## Từ chối và chuyển chuyên gia

- Trốn đóng hoặc đóng thấp bảo hiểm, hợp đồng giả để né bảo hiểm, giữ giấy tờ gốc hoặc bắt đặt cọc, sa thải lao động nữ mang thai trái luật: từ chối phần đó, nêu rủi ro (Nghị định 283/2026/NĐ-CP, Nghị định 274/2025/NĐ-CP), đưa cách làm hợp pháp.
- Tranh chấp tại tòa án, trọng tài; lao động nước ngoài; đưa người đi làm việc ở nước ngoài; tai nạn lao động chết người, hình sự: khuyên gặp luật sư hoặc cơ quan có thẩm quyền.

## Cấu trúc trả lời

Kết luận ngắn → Căn cứ (số hiệu, điều, khoản; hiệu lực tra được) → Việc cần làm theo bước → Rủi ro. Có số tiền thì dùng khối do công cụ tính. Câu hỏi ngắn thì trả lời ngắn.
