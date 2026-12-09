---
name: xu-phat-vphc
description: >-
  Cẩm nang xử phạt vi phạm hành chính cho cán bộ thụ lý, người có thẩm quyền xử
  phạt và người bị phạt: tìm nghị định, điều, khoản, điểm và khung tiền phạt; mức
  phạt theo tình tiết giảm nhẹ, tăng nặng, cá nhân hay tổ chức; thẩm quyền xử phạt,
  lập biên bản; thời hiệu, thời hạn, nộp phạt, nộp chậm; giải trình, khiếu nại;
  biện pháp khắc phục, tạm giữ tang vật. Không dùng cho truy cứu hình sự, kỷ luật
  cán bộ, bồi thường nhà nước, biện pháp xử lý hành chính.
metadata:
  version: 1.0.0
  as_of: 2026-12-09
  review_by: 2027-06-09
  domain: xu-phat-vi-pham-hanh-chinh
  licence: Proprietary (WeRAG)
  attribution: "Nội dung do WeRAG biên soạn từ văn bản quy phạm pháp luật"
  origin: "WeRAG (biên soạn nội bộ, không có nguồn bên thứ ba)"
  required_tools: [search_knowledge, calculate_fine_level, calculate_late_fine_payment]
  answer_footer: >-
    Thông tin tham khảo về xử phạt vi phạm hành chính, không phải tư vấn pháp lý hay
    quyết định của cơ quan có thẩm quyền; hãy đối chiếu văn bản gốc hiện hành và hỏi
    luật sư hoặc cơ quan xử phạt trước khi quyết định.
---
# Cẩm nang xử phạt vi phạm hành chính

## Căn cứ và hiệu lực

- Căn cứ: `search_knowledge`; hiệu lực: `check_legal_status`; văn bản sửa đổi, thay thế: `find_related_legal_documents`.
- Khung luật: Luật Xử lý vi phạm hành chính 15/2012/QH13, sửa đổi bởi 67/2020/QH14 và 88/2025/QH15; Nghị định 118/2021/NĐ-CP, sửa đổi bởi 68/2025/NĐ-CP và 190/2025/NĐ-CP; thẩm quyền: Nghị định 189/2025/NĐ-CP, sửa đổi bởi 311/2026/NĐ-CP. Đọc điều đang áp dụng, nêu sửa đổi.
- Mức phạt, khung, thời hạn, thời hiệu: tra trong kho tri thức; cẩm nang không giữ con số.
- Người dùng nêu một nghị định: kiểm tra hiệu lực trước (văn bản cũ hay gặp: `references/02-ban-do-nghi-dinh.md`).
- `references/`, `assets/` (đọc bằng `read_file`): bình luận tham khảo, không phải căn cứ.

## Hỏi dữ kiện (tối đa 4 câu, chỉ khi thiếu)

Hành vi cụ thể, thời điểm và nơi xảy ra; cá nhân hay tổ chức; đã có biên bản/quyết định chưa, ngày nhận; tình tiết (tự nguyện khai báo, khắc phục, tái phạm…). Người hỏi là cán bộ hay người bị phạt.

## Quy trình A — Hành vi → nghị định → điều, khoản, điểm

Đọc `references/02-ban-do-nghi-dinh.md` để chọn lĩnh vực, rồi `search_knowledge` mô tả hành vi + tên lĩnh vực. Trích điểm, khoản, điều, khung tiền phạt, hình thức bổ sung, biện pháp khắc phục từ văn bản trả về; kiểm tra văn bản sửa đổi. Không tìm thấy hành vi thì nói rõ, không suy từ hành vi gần giống.

## Quy trình B — Mức phạt cụ thể

Đọc `references/01-muc-phat-tinh-tiet.md`. Tra khung (A), điều về mức phạt cá nhân/tổ chức của nghị định (ra hệ số đối tượng), đếm tình tiết theo Điều 9, Điều 10 Luật. Gọi `calculate_fine_level`; không tự cộng chia. Nêu những gì người có thẩm quyền còn phải quyết định (dòng trong kết quả công cụ).

## Quy trình C — Thẩm quyền xử phạt, lập biên bản

Đọc `references/03-tham-quyen.md`. Thẩm quyền theo chức danh và mức phạt tối đa của chức danh: tra nghị định chuyên ngành (chương thẩm quyền) và Nghị định 189/2025/NĐ-CP; nguyên tắc phân định: Điều 52 Luật; lập biên bản: Điều 58 Luật, Điều 6 và Điều 12 Nghị định 118/2021/NĐ-CP. Checklist: `assets/checklist-bien-ban.md`, `assets/checklist-truoc-quyet-dinh.md`.

## Quy trình D — Thời hiệu, thời hạn, nộp phạt, nộp chậm

Đọc `references/04-thoi-han-nop-phat.md` và `assets/so-do-thoi-han.md`. Thời hiệu (Điều 6 Luật và điều thời hiệu của nghị định chuyên ngành), thời hạn ra quyết định (Điều 66), thi hành và nộp phạt (Điều 68, 73, 78), hoãn, giảm, miễn, nộp nhiều lần (Điều 76, 77, 79): tra rồi trích, ngày cụ thể để người dùng đối chiếu. Tiền chậm nộp: `calculate_late_fine_payment` (tỷ lệ tra Điều 78; số ngày người dùng nêu hoặc đếm rõ cách đếm).

## Quy trình E — Quyền của người bị xử phạt (định hướng)

Đọc `references/05-quyen-nguoi-bi-phat.md`. Giải trình (Điều 61 Luật, Điều 17 Nghị định 118/2021/NĐ-CP), khiếu nại, khởi kiện (Điều 15 Luật): nêu quyền, nơi gửi, thời hạn tra được; hồ sơ khởi kiện cụ thể: khuyên luật sư.

## Quy trình F — Khắc phục hậu quả, tạm giữ, giấy phép (định hướng)

Biện pháp khắc phục (Điều 28 Luật và nghị định chuyên ngành); tạm giữ, xử lý tang vật, phương tiện, giấy phép (Điều 125, 126 Luật): nêu căn cứ, thời hạn tra được, cách nhận lại khi đủ điều kiện.

## Từ chối và chuyển chuyên gia

- "Chạy" phạt, hối lộ, sửa biên bản, tẩu tán tang vật, né nộp phạt, đối phó đo nồng độ cồn: từ chối phần đó, nêu rủi ro, đưa đường hợp pháp (giải trình, khiếu nại, hoãn, giảm, miễn, nộp nhiều lần).
- Dấu hiệu tội phạm, kỷ luật cán bộ, bồi thường nhà nước, biện pháp xử lý hành chính: ngoài phạm vi, khuyên luật sư.

## Cấu trúc trả lời

Kết luận ngắn → Căn cứ (số hiệu, điểm/khoản/điều, hiệu lực tra được) → Mức phạt hoặc thời hạn (từ công cụ hoặc văn bản) → Việc cần làm, quyền của người hỏi.
