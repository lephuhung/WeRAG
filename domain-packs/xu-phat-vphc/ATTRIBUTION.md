# xu-phat-vphc — nguồn gốc và giấy phép

## Nguồn

- Nội dung do WeRAG biên soạn ngày 09/12/2026 từ văn bản quy phạm pháp luật trong danh mục `legal_documents` và kho tri thức VBPL của hệ thống. Không dùng skill, giáo trình hay bài viết của bên thứ ba.
- Văn bản quy phạm pháp luật không thuộc đối tượng bảo hộ quyền tác giả; gói không trích nguyên văn điều luật dài, chỉ tóm tắt và chỉ chỗ tra.

## Giấy phép

- Proprietary (WeRAG). Dùng trong sản phẩm WeRAG; không phân phối lại ngoài sản phẩm.

## Cách kiểm chứng khi biên soạn (09/12/2026)

- Mỗi số hiệu trong `catalogue.yaml` được tra trên bảng `legal_documents` (số hiệu, tên, trạng thái, ngày hiệu lực, ngày hết hiệu lực) và bảng quan hệ văn bản (sửa đổi, thay thế, bãi bỏ) — chỉ đọc.
- Mỗi điều ghi trong `articles` được đọc trong toàn văn của kho tri thức để xác nhận đúng chủ đề (tiêu đề điều và nội dung liên quan).
- Quy tắc mức phạt theo tình tiết lấy từ khoản 4 Điều 23 Luật Xử lý vi phạm hành chính (bản sửa đổi của Luật 67/2020/QH14) và Điều 9 Nghị định 118/2021/NĐ-CP bản do Nghị định 68/2025/NĐ-CP thay thế: mức trung bình; còn một tình tiết thì khoảng "từ trên mức tối thiểu đến dưới mức trung bình" hoặc "từ trên mức trung bình đến dưới mức tối đa"; từ hai tình tiết trở lên thì mức tối thiểu/tối đa; giảm trừ một–một; nghị định chuyên ngành có quy định riêng thì áp dụng quy định đó.
- Tiền chậm nộp: khoản 1 Điều 78 Luật (bản sửa đổi của Luật 67/2020/QH14); tỷ lệ là biến tra trong kho, không ghi trong gói.
- Văn bản cũ trong danh mục để nhận diện (không làm căn cứ): 100/2019/NĐ-CP (danh mục: hết hiệu lực một phần), 144/2021/NĐ-CP (hết hiệu lực toàn bộ), 16/2022/NĐ-CP (hết hiệu lực toàn bộ). Chúng có mặt để bộ eval kiểm tra việc nêu trạng thái khi người dùng nhắc tới.

## Văn bản muốn dùng nhưng không đưa vào

- Nghị định 125/2020/NĐ-CP (thuế, hóa đơn): có trong danh mục nhưng toàn văn trong kho chưa đủ để xác nhận điều; lĩnh vực thuế được tra bằng search_knowledge.
- Nghị định xử phạt lĩnh vực y tế: danh mục ghi mâu thuẫn (văn bản cũ vẫn "còn hiệu lực" trong khi có quan hệ bãi bỏ bởi văn bản mới) — không đưa vào bản đồ cho tới khi danh mục được rà.

## Rà soát an toàn

Gói không có script, URL, lệnh gọi tool lạ; lint của registry (`TestShippedPacksAreValid`) 0 phát hiện.

## CHANGELOG

- 1.0.0 (09/12/2026): bản đầu tiên. 18 số hiệu, 3 công thức (2 tool: `calculate_fine_level`, `calculate_late_fine_payment`), 5 tệp tham khảo, 3 checklist, bộ eval.
