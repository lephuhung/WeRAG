# hop-dong-dan-su-thuong-mai — nguồn gốc và giấy phép

## Nguồn

- Nội dung do WeRAG tự soạn ngày 09/12/2026 từ văn bản quy phạm pháp luật trong danh mục `legal_documents` và kho tri thức VBPL; không dùng skill, tài liệu hay mẫu của bên thứ ba.
- Văn bản quy phạm pháp luật không thuộc đối tượng bảo hộ quyền tác giả; phần bình luận, checklist, mẫu thuộc WeRAG.

## Giấy phép

- Proprietary (WeRAG). Không có giấy phép nguồn mở; không có điều kiện ghi công bên thứ ba.
- Miễn trừ trách nhiệm nằm ở `answer_footer` (do mã chèn cuối mỗi câu trả lời).

## Đối chiếu danh mục khi soạn (09/12/2026, DB dev, chỉ đọc)

| Số hiệu | Trạng thái trong danh mục | Hiệu lực từ | Cách kiểm tra điều trích |
|---|---|---|---|
| 91/2015/QH13 Bộ luật Dân sự | Còn hiệu lực | 01/01/2017 | Đọc toàn văn trong KB (các điều trong `catalogue.yaml`) |
| 36/2005/QH11 Luật Thương mại | Hết hiệu lực một phần | 01/01/2006 | Không có toàn văn trong KB nào. Điều 306: Nghị quyết 01/2019/NQ-HĐTP Điều 11 dẫn đúng; Điều 301 (mức phạt), Điều 319 (thời hiệu): đối chiếu nguồn thứ cấp (bài bình luận pháp lý), cần SuperAdmin xác nhận khi nạp toàn văn |
| 27/2026/QH16 Luật sửa đổi Luật Thương mại… | Chưa có hiệu lực | 01/07/2027 | Đọc toàn văn trong KB: Điều 1 khoản 11 (bãi bỏ), Điều 5 (hiệu lực, mốc riêng cho nội dung bãi bỏ), Điều 6 (chuyển tiếp) |
| 01/2019/NQ-HĐTP | Còn hiệu lực | 15/03/2019 | Đọc toàn văn trong KB; không ấn định số ngày cơ sở của năm |
| 21/2021/NĐ-CP | Còn hiệu lực | 15/05/2021 | Đọc Điều 37, Điều 38 trong KB |
| 46/2024/QH15 Luật Công chứng | Còn hiệu lực (có luật sửa đổi 04/2026 chưa có hiệu lực, không trích) | 01/07/2025 | Đọc Điều 3, Điều 6 trong KB |
| 20/2023/QH15 Luật Giao dịch điện tử | Hết hiệu lực một phần | 01/07/2024 | Đọc Điều 34–36 trong KB; phần bị bãi bỏ (Luật Chuyển đổi số) không thuộc các điều này |
| 19/2023/QH15 Luật Bảo vệ quyền lợi người tiêu dùng | Còn hiệu lực | 01/07/2024 | Đọc Điều 23, 25, 28 trong KB |
| 54/2010/QH12 Luật Trọng tài thương mại | Còn hiệu lực | 01/01/2011 | Đọc Điều 2, 5, 16, 18 trong KB |
| 27/2023/QH15 Luật Nhà ở | Hết hiệu lực một phần | 01/08/2024 | Đọc Điều 164 trong KB |
| 29/2023/QH15 Luật Kinh doanh bất động sản | Hết hiệu lực một phần | 01/08/2024 | Đọc Điều 44 trong KB |

Luật Công chứng sửa đổi (04/2026) chưa có hiệu lực nên không đưa vào danh mục gói; `find_related_legal_documents` trả về khi cần.

## Tool Go

- `calculate_contract_penalty`, `calculate_late_payment_interest` (`internal/agent/domaintools/hopdong`): mức trần phạt và lãi suất giới hạn là tham số tra trong KB (kèm số hiệu căn cứ), không có giá trị mặc định; trần phạt phải chọn rõ (`muc_tran` hoặc `khong_ap_dung_tran`); số ngày cơ sở của năm là tham số bắt buộc vì Nghị quyết 01/2019/NQ-HĐTP không ấn định; lãi đơn, không nhập gốc.

## CHANGELOG

- 1.0.0 (09/12/2026): bản đầu, 11 số hiệu, 5 công thức, 6 tệp bình luận, 3 tệp mẫu/checklist.
