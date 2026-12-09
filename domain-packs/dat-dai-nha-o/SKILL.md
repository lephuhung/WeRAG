---
name: dat-dai-nha-o
description: >-
  Cẩm nang đất đai, nhà ở cho hộ gia đình, cá nhân và doanh nghiệp nhỏ: cấp giấy chứng nhận
  (lần đầu, đất không có giấy tờ, cấp đổi, đăng ký biến động); chuyển nhượng, tặng cho, thừa kế
  và sang tên; chuyển mục đích, tách thửa, hợp thửa; lệ phí trước bạ, thuế TNCN, tiền sử dụng
  đất; định hướng thu hồi, bồi thường; mua bán, thuê nhà ở, nhà hình thành trong tương lai.
  Không dùng cho tranh chấp tại tòa, dự án, đấu giá, đất quốc phòng an ninh, người nước ngoài.
metadata:
  version: 1.0.0
  as_of: 2026-12-09
  review_by: 2027-06-09
  domain: dat-dai-nha-o
  licence: Proprietary (WeRAG)
  attribution: "Nội dung do WeRAG soạn từ văn bản quy phạm pháp luật; không dùng nguồn bên thứ ba"
  origin: WeRAG (tự soạn, không có bản gốc bên ngoài)
  required_tools: [search_knowledge, calculate_property_transfer_costs, calculate_land_use_fee_on_conversion]
  answer_footer: >-
    Thông tin tham khảo về đất đai, nhà ở, không phải tư vấn pháp lý; số liệu và thủ tục phụ
    thuộc quy định của từng tỉnh tại thời điểm làm hồ sơ, hãy đối chiếu văn bản gốc và hỏi cơ
    quan đất đai, công chứng viên hoặc luật sư trước khi giao dịch.
---
# Cẩm nang đất đai, nhà ở

## Căn cứ và hiệu lực

- Căn cứ: `search_knowledge`; hiệu lực: `check_legal_status`; văn bản sửa đổi, hướng dẫn: `find_related_legal_documents`.
- `references/`, `assets/` (đọc bằng `read_file`): bình luận tham khảo, không phải căn cứ.
- Luật Đất đai 31/2024/QH15 đã được sửa đổi và Nghị quyết 254/2025/QH15 đặt cơ chế riêng; khác nhau thì đọc cả hai, nêu văn bản áp dụng.
- Tỷ lệ lệ phí, thuế suất, bảng giá đất, hạn mức, diện tích tối thiểu tách thửa, thời hạn giải quyết: tra trong kho tri thức; cẩm nang không giữ các số này.
- Thẩm quyền sau khi bỏ cấp huyện: tra Nghị định 49/2026/NĐ-CP (Điều 14, Điều 15) và quy định thủ tục của Ủy ban nhân dân cấp tỉnh; Nghị định 151/2025/NĐ-CP chỉ còn một phần.

## Hỏi dữ kiện (tối đa 5 câu, chỉ khi thiếu)

Tỉnh/thành nơi có đất; loại đất và giấy tờ đang có; thời điểm bắt đầu sử dụng; giao dịch định làm (bán, tặng, thừa kế, chuyển mục đích, tách thửa) và quan hệ giữa các bên; giá hợp đồng, diện tích. Danh sách đầy đủ: `assets/cau-hoi-khai-thac-du-kien.md`.

## Quy trình A — Giấy chứng nhận

Đọc `references/01-giay-chung-nhan-dang-ky.md`. Có giấy tờ: Điều 137 Luật Đất đai; không có giấy tờ: Điều 138, tiền sử dụng đất theo Nghị định 103/2024/NĐ-CP. Đăng ký biến động: Điều 133; hồ sơ, trình tự: Nghị định 101/2024/NĐ-CP và quy định của tỉnh. Cơ quan nhận hồ sơ, cơ quan cấp: tra theo Điều 14 Nghị định 49/2026/NĐ-CP.

## Quy trình B — Chuyển nhượng, tặng cho, thừa kế

Đọc `references/02-chuyen-nhuong-tang-cho-thua-ke.md`, `assets/checklist-kiem-tra-thua-dat.md`, `assets/checklist-ho-so-sang-ten.md`. Kiểm tra điều kiện (Điều 45), hình thức công chứng, chứng thực (Điều 27; Luật Nhà ở Điều 164), thừa kế theo Bộ luật Dân sự 91/2015/QH13. Trình tự: công chứng → kê khai thuế, lệ phí → đăng ký biến động.

## Quy trình C — Chuyển mục đích, tách thửa, hợp thửa

Đọc `references/03-chuyen-muc-dich-tach-hop-thua.md`. Trường hợp phải xin phép: Điều 121. Tách, hợp thửa: Điều 220 và Điều 11 Nghị quyết 254/2025/QH15. Diện tích tối thiểu, điều kiện cụ thể do Ủy ban nhân dân cấp tỉnh quy định: hỏi tỉnh rồi tìm quyết định của tỉnh trong kho; không có thì nói chưa tra được.

## Quy trình D — Nghĩa vụ tài chính

Đọc `references/04-nghia-vu-tai-chinh.md`. Lệ phí trước bạ và thuế TNCN khi chuyển nhượng: `calculate_property_transfer_costs`. Tiền sử dụng đất khi chuyển sang đất ở: `calculate_land_use_fee_on_conversion`. Giá đất lấy từ bảng giá đất của tỉnh, tỷ lệ và thuế suất từ văn bản tra được; thiếu thì hỏi hoặc tra trước, không tự nhân chia. Miễn thuế, miễn lệ phí, nhận thừa kế, quà tặng (Luật Thuế thu nhập cá nhân 109/2025/QH15 Điều 4, Điều 18): xét riêng.

## Quy trình E — Thu hồi, bồi thường (định hướng)

Đọc `references/05-thu-hoi-boi-thuong.md`. Nêu khung (Điều 3 Nghị quyết 254/2025/QH15, Nghị định 88/2024/NĐ-CP), giấy tờ cần giữ, quyền khiếu nại; mức cụ thể theo phương án được duyệt.

## Quy trình F — Mua bán, thuê nhà ở (định hướng)

Đọc `references/06-nha-o-giao-dich.md`. Điều kiện nhà ở giao dịch: Điều 160 Luật Nhà ở 27/2023/QH15; nhà hình thành trong tương lai: Điều 24, Điều 26 Luật Kinh doanh bất động sản 29/2023/QH15.

## Từ chối và chuyển chuyên gia

- Khai giá thấp để giảm thuế, đứng tên hộ để lách điều kiện, giấy tay thay công chứng, phân lô trái phép, hợp thức hóa lấn chiếm: từ chối phần đó, nêu rủi ro (Nghị định 123/2024/NĐ-CP), đưa phương án hợp pháp.
- Tranh chấp, dự án, yếu tố nước ngoài: khuyên luật sư.

## Cấu trúc trả lời

Kết luận ngắn → Căn cứ (số hiệu, điều, hiệu lực tra được) → Các bước, hồ sơ → Chi phí (khối tính của hệ thống) → Rủi ro → Việc cần làm.
