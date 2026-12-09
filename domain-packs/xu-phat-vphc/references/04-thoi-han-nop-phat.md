> Bình luận tham khảo — không phải căn cứ. Số ngày, số năm, tỷ lệ và ngưỡng tiền phạt của từng thời hạn phải tra trong kho tri thức; tệp này chỉ nói tra ở đâu và đếm thế nào.

# 04 — Thời hiệu, thời hạn, nộp phạt, nộp chậm

## Bốn mốc khác nhau (hay bị nhầm)

| Mốc | Câu hỏi | Tra ở đâu |
| --- | --- | --- |
| Thời hiệu xử phạt | Còn được xử phạt hành vi này không? | Điều 6 Luật Xử lý vi phạm hành chính 15/2012/QH13 (khoản 1 điểm a, c đã được Luật 88/2025/QH15 sửa) và điều thời hiệu của nghị định chuyên ngành |
| Thời hạn ra quyết định | Kể từ biên bản, bao lâu phải có quyết định? | Điều 66 Luật (các trường hợp phức tạp, giải trình, gia hạn) |
| Thời hạn thi hành, nộp phạt | Nhận quyết định rồi, nộp trong bao lâu? | Điều 68, Điều 73, Điều 78 Luật (Điều 78 khoản 1 đã được Luật 67/2020/QH14 sửa) |
| Thời hiệu thi hành quyết định | Quá bao lâu thì không thi hành nữa? | Điều 74 Luật |

## Thời hiệu xử phạt — cách đếm

- Luật quy định thời hiệu chung và nhóm lĩnh vực có thời hiệu dài hơn; thuế, kiểm toán độc lập theo luật riêng. Xác định lĩnh vực trước, rồi tra con số.
- Mốc bắt đầu: hành vi đã kết thúc → từ lúc chấm dứt hành vi; hành vi đang thực hiện → từ lúc phát hiện. Nghị định chuyên ngành thường liệt kê hành vi nào là "đã kết thúc", hành vi nào "đang thực hiện" — đọc điều thời hiệu của nghị định đó.
- Cố tình trốn tránh, cản trở việc xử phạt: thời hiệu tính lại từ khi chấm dứt việc trốn tránh (Điều 6).
- Hồ sơ do cơ quan tố tụng chuyển sang: đọc điểm c khoản 1 Điều 6 bản sửa đổi 2025.
- Hết thời hiệu: không ra quyết định xử phạt, nhưng có thể vẫn áp dụng biện pháp khắc phục hậu quả (Điều 65 Luật) — tra trước khi nói.

## Thời hạn ra quyết định

Điều 66 Luật: thời hạn thường, thời hạn dài hơn cho vụ phức tạp hoặc có giải trình, và gia hạn có văn bản. Quá thời hạn thì không ra quyết định phạt tiền nhưng vẫn có thể áp dụng một số biện pháp (Điều 66 khoản 2). Đếm từ ngày lập biên bản.

## Nộp tiền phạt

- Thời hạn nộp tính từ ngày nhận quyết định (Điều 68, Điều 73); quyết định ghi tài khoản nộp. Hình thức nộp, chứng từ: Điều 20, Điều 21 Nghị định 118/2021/NĐ-CP.
- Xử phạt không lập biên bản (phạt tại chỗ, mức nhỏ — ngưỡng tra Điều 56 Luật, đã được Luật 88/2025/QH15 sửa).
- Khó khăn về kinh tế: **hoãn** (Điều 76), **giảm, miễn** (Điều 77), **nộp nhiều lần** (Điều 79) — mỗi đường có ngưỡng tiền phạt và giấy xác nhận riêng; tra điều kiện rồi hướng dẫn làm đơn gửi người đã ra quyết định. Thời gian xem xét giảm, miễn hoặc nộp nhiều lần không tính là chậm nộp (Điều 20 Nghị định 118/2021/NĐ-CP).

## Tiền chậm nộp

- Căn cứ: khoản 1 Điều 78 Luật (bản sửa đổi): quá thời hạn thì bị cưỡng chế và mỗi ngày chậm nộp phải nộp thêm một tỷ lệ trên số tiền phạt chưa nộp. Tra tỷ lệ trong văn bản, rồi gọi `calculate_late_fine_payment`.
- Số ngày chậm: từ ngày kế tiếp ngày cuối của thời hạn thi hành đến ngày nộp; trừ thời gian xem xét hoãn, giảm, miễn, nộp nhiều lần. Công cụ không đếm ngày — nêu rõ cách đếm đã dùng.
- Cơ quan thu tiền phạt tính và thu tiền chậm nộp theo quyết định (Điều 20 khoản 3 Nghị định 118/2021/NĐ-CP); kết quả của trợ lý chỉ để đối chiếu.

## Bảng ghi nhanh (không có số ngày)

Xem `assets/so-do-thoi-han.md`.
