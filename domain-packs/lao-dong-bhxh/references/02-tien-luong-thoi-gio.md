> Bình luận tham khảo — không phải căn cứ. Mức lương tối thiểu vùng, tỷ lệ làm thêm giờ, giới hạn giờ làm thêm, số ngày nghỉ lễ và nghỉ hằng năm phải tra văn bản hiện hành trong kho tri thức.

# 02 — Tiền lương, làm thêm giờ, nghỉ ngơi

## Tiền lương và lương tối thiểu

- Tiền lương gồm mức lương theo công việc hoặc chức danh, phụ cấp lương và các khoản bổ sung khác (Bộ luật Lao động Điều 90). Mức lương theo công việc không được thấp hơn lương tối thiểu.
- Lương tối thiểu tháng và giờ theo vùng: Nghị định 293/2025/NĐ-CP Điều 3; vùng xác định theo nơi hoạt động của người sử dụng lao động (khoản 3 Điều 3 và Phụ lục). Không nhớ sẵn mức tiền: tra Điều 3.
- Mức lương cơ sở (Nghị định 161/2026/NĐ-CP) áp dụng cho khu vực nhà nước; doanh nghiệp tư nhân dùng lương tối thiểu vùng. Mức lương cơ sở vẫn liên quan doanh nghiệp vì là mức tham chiếu để tính mức trần đóng BHXH, BHYT (xem `05-bao-hiem.md`).

## Làm thêm giờ (Điều 107) và tiền lương làm thêm (Điều 98)

- Điều kiện làm thêm: có sự đồng ý của người lao động và trong giới hạn số giờ theo ngày, tháng, năm (Điều 107; trường hợp đặc biệt Điều 108).
- Tiền lương làm thêm = tiền lương giờ thực trả × tỷ lệ theo loại ngày × số giờ (Nghị định 145/2020/NĐ-CP Điều 55). Ba loại ngày có ba mức ít nhất khác nhau: ngày thường, ngày nghỉ hằng tuần, ngày nghỉ lễ tết và ngày nghỉ có hưởng lương. Người hưởng lương ngày làm vào ngày lễ còn được tiền lương của chính ngày lễ.
- Tiền lương giờ thực trả tính từ tiền lương thực trả của tháng (không gồm tiền làm thêm, làm đêm, thưởng, các khoản hỗ trợ không gắn với công việc) chia cho số giờ làm việc bình thường thực tế (điểm a khoản 1 Điều 55).
- Làm việc vào ban đêm: trả thêm một tỷ lệ tiền lương (khoản 2 Điều 98, Nghị định 145/2020/NĐ-CP Điều 56); khung giờ ban đêm: Điều 106.
- Làm thêm giờ vào ban đêm: ngoài tiền làm thêm và phần trả thêm làm đêm, còn trả thêm một tỷ lệ tính trên tiền lương giờ ban ngày của ngày đó (khoản 3 Điều 98; Nghị định 145/2020/NĐ-CP Điều 57 điểm b xác định tiền lương giờ ban ngày tùy ngày đó ban ngày có làm thêm hay không và loại ngày).
- Phép tính: công cụ `calculate_overtime_pay` — mỗi loại ngày một lần gọi; các tỷ lệ tra trong văn bản.

## Nghỉ lễ, nghỉ hằng năm

- Ngày nghỉ lễ, tết hưởng nguyên lương và cách bố trí khi trùng ngày nghỉ hằng tuần: Điều 112 (có thể đã được sửa đổi — kiểm tra bằng `find_related_legal_documents`).
- Nghỉ hằng năm: số ngày theo điều kiện làm việc (Điều 113), tăng thêm theo thâm niên (Điều 114); làm chưa đủ năm thì tính theo tỷ lệ; chưa nghỉ hết khi thôi việc thì được thanh toán tiền lương những ngày chưa nghỉ (Điều 113). Thời gian được tính là thời gian làm việc để tính ngày nghỉ: Nghị định 145/2020/NĐ-CP Điều 65.

## Rủi ro thường gặp

Trả lương thấp hơn lương tối thiểu vùng, không trả hoặc trả thiếu tiền làm thêm, làm thêm quá giới hạn: bị xử phạt theo Nghị định 283/2026/NĐ-CP (Điều 23, 24) và phải trả đủ phần còn thiếu.
