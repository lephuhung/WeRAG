# lao-dong-bhxh — nguồn gốc và giấy phép

## Nguồn

- Nội dung do WeRAG biên soạn ngày 09/12/2026 từ văn bản quy phạm pháp luật có trong danh mục `legal_documents` và kho tri thức VBPL công khai của WeRAG. Không dùng skill, tài liệu hay mã của bên thứ ba.
- Giấy phép: Proprietary (WeRAG). Trích văn bản quy phạm pháp luật không thuộc đối tượng bảo hộ quyền tác giả.

## Đối chiếu khi biên soạn (09/12/2026, DB dev, chỉ đọc)

- Mọi số hiệu trong `catalogue.yaml` có trong `legal_documents`; tất cả còn hiệu lực (toàn bộ hoặc một phần) và có toàn văn trong KB công khai (liên kết đã duyệt), trừ khi ghi khác ở dưới.
- Điều được trích (`articles`) đã đọc trong toàn văn ở KB: tiêu đề điều và nội dung liên quan.
- Văn bản thay thế đã kiểm qua `legal_document_relations` và ngày hết hiệu lực:
  - Nghị định 12/2022 về xử phạt lao động hết hiệu lực toàn bộ 10/09/2026, được thay bằng Nghị định 283/2026/NĐ-CP.
  - Nghị định 74/2024 về lương tối thiểu hết hiệu lực 01/01/2026 → Nghị định 293/2025/NĐ-CP.
  - Nghị định 73/2024 về lương cơ sở hết hiệu lực 01/07/2026 → Nghị định 161/2026/NĐ-CP.
  - Nghị định 28/2015 về bảo hiểm thất nghiệp hết hiệu lực 01/01/2026 → Nghị định 374/2025/NĐ-CP (Luật Việc làm 74/2025/QH15).
  - Nghị định 115/2015 hướng dẫn BHXH bắt buộc hết hiệu lực 01/07/2025 → Nghị định 158/2025/NĐ-CP.
  - Các văn bản đã hết hiệu lực chỉ dùng làm câu hỏi trạng thái trong `evals/`, không nằm trong danh mục gói.
- Công thức trong Nghị định 145/2020/NĐ-CP Điều 56, 57 là bảng hình trong bản gốc và không có trong văn bản KB; công thức tiền lương làm đêm, làm thêm giờ ban đêm của gói dựng từ khoản 2, 3 Điều 98 Bộ luật Lao động và điểm b khoản 1 Điều 57 của nghị định (định nghĩa tiền lương giờ ban ngày), đều đã đọc.
- Quy tắc làm tròn thời gian tính trợ cấp theo nửa năm: Nghị định 145/2020/NĐ-CP Điều 8 khoản 3 điểm c (đã đọc).

## Không đưa vào danh mục

- Luật Bảo hiểm y tế gốc (25/2008/QH12): không có toàn văn trong KB và số hiệu trùng với một nghị quyết khác trong danh mục; gói dẫn Điều 13 qua luật sửa đổi 51/2024/QH15 và Nghị định 188/2025/NĐ-CP.
- Luật An toàn, vệ sinh lao động: không cần cho các quy trình của gói; tỷ lệ đóng quỹ tai nạn lao động dẫn Nghị định 58/2020/NĐ-CP.

## Rà soát an toàn

Tệp ship không chứa URL, mệnh lệnh ẩn hay tên tool ngoài `required_tools` và tool luôn bật (lint của registry, `TestShippedPacksAreValid`).

## CHANGELOG

- 1.0.0 (09/12/2026): bản đầu tiên. 13 số hiệu; 3 công cụ tính (`calculate_overtime_pay`, `calculate_severance_allowance`, `calculate_social_insurance_contribution`), 11 công thức; 33 câu eval.
