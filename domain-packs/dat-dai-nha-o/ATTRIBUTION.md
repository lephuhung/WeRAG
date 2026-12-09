# dat-dai-nha-o — nguồn gốc và giấy phép

## Nguồn

- Gói do WeRAG tự soạn ngày 09/12/2026 từ văn bản quy phạm pháp luật trong kho tri thức của nền tảng. Không có bản gốc bên ngoài, không dùng nội dung của bên thứ ba.
- Giấy phép: Proprietary (WeRAG). Trích văn bản quy phạm pháp luật không thuộc đối tượng bảo hộ quyền tác giả.
- Miễn trừ trách nhiệm nằm ở `answer_footer` (mã chèn cuối mỗi câu trả lời).

## Cách kiểm chứng khi soạn

- Số hiệu, tên, trạng thái, ngày hiệu lực: đối chiếu danh mục văn bản pháp luật của nền tảng (đọc ngày 09/12/2026). `catalogue.yaml` không ghi trạng thái; model xác nhận bằng `check_legal_status` khi trả lời.
- Từng điều được dẫn (`articles` trong `catalogue.yaml`, `basis` trong `formulas.yaml`) đã được đọc trong nội dung văn bản ở kho tri thức, gồm cả văn bản sửa đổi (Nghị định 50/2026/NĐ-CP sửa Nghị định 103/2024/NĐ-CP; Nghị định 175/2025/NĐ-CP sửa Nghị định 10/2022/NĐ-CP; Nghị định 226/2025/NĐ-CP sửa Nghị định 101/2024/NĐ-CP và Nghị định 151/2025/NĐ-CP).
- Thẩm quyền sau khi bỏ cấp huyện được lấy từ Nghị định 49/2026/NĐ-CP Điều 14, Điều 15 và Nghị định 151/2025/NĐ-CP Điều 5, không từ trí nhớ.
- Công thức tool: xem `formulas.yaml`; mọi tỷ lệ, giá là đầu vào bắt buộc nguồn kho tri thức, không có giá trị mặc định.

## Chỗ kho tri thức còn thiếu (khi soạn)

- Nghị định 10/2022/NĐ-CP trong kho chủ yếu là ảnh, chưa đọc được Điều 8 dạng chữ; mức thu lệ phí trước bạ nhà đất được đối chiếu gián tiếp qua Thông tư 117/2026/TT-BTC.
- Công thức tiền sử dụng đất theo thời hạn còn lại (đất thuê, đất phi nông nghiệp có thời hạn chuyển sang đất ở) trong kho là ảnh: tool không tính các trường hợp này.
- Bảng giá đất, hệ số điều chỉnh, hạn mức, diện tích tối thiểu tách thửa và quy định thủ tục của từng tỉnh cần có trong kho thì gói mới trả lời được phần địa phương.
- Văn bản đã ban hành nhưng chưa có hiệu lực tại ngày soạn (sửa đổi lệ phí trước bạ, sửa đổi Luật Công chứng) không được dẫn; xem lại khi đến kỳ rà soát.

## CHANGELOG

- 1.0.0 (09/12/2026): bản đầu. Quy trình A–F, tool `calculate_property_transfer_costs` và `calculate_land_use_fee_on_conversion`, sáu tệp bình luận, ba tệp mẫu, bộ câu đánh giá.
