> Bình luận tham khảo — không phải căn cứ. Khung tiền phạt, hệ số, mức phạt tối đa và mọi con số phải tra trong kho tri thức.

# 01 — Xác định mức phạt tiền cụ thể

## Văn bản cần đọc (bản đang áp dụng)

- Luật Xử lý vi phạm hành chính 15/2012/QH13: Điều 3 (nguyên tắc, trong đó có quan hệ mức phạt cá nhân – tổ chức), Điều 9 (tình tiết giảm nhẹ), Điều 10 (tình tiết tăng nặng), Điều 23 (phạt tiền; khoản 4 đã được Luật 67/2020/QH14 sửa), Điều 24 (mức phạt tiền tối đa theo lĩnh vực; đã được Luật 88/2025/QH15 sửa).
- Nghị định 118/2021/NĐ-CP, Điều 9 — đã được Nghị định 68/2025/NĐ-CP thay toàn bộ (Điều 1 của nghị định sửa đổi). Đọc bản sửa đổi, không đọc bản gốc 2021.
- Nghị định xử phạt của lĩnh vực: điều "mức phạt tiền" hoặc "đối tượng áp dụng" ở đầu nghị định cho biết khung ghi cho cá nhân hay cho tổ chức.

## Cách làm từng bước

1. **Tìm đúng khung** (quy trình A): điểm, khoản, điều của nghị định xử phạt hiện hành mô tả đúng hành vi. Khung là mức tối thiểu – tối đa ghi tại khoản đó.
2. **Khung ghi cho ai?** Phần lớn nghị định ghi khung cho cá nhân và quy định mức đối với tổ chức theo một hệ số; một số nghị định làm ngược lại — ví dụ Nghị định 339/2026/NĐ-CP (xây dựng) ghi khung cho tổ chức, cá nhân theo tỷ lệ của tổ chức (Điều 5). Hệ số đối tượng là số tra được trong điều đó; khung ghi đúng cho đối tượng đang xét thì hệ số là 1. Một số khoản có ngoại lệ (khoản ghi riêng cho cá nhân hoặc tổ chức) — đọc hết điều về mức phạt.
3. **Đếm tình tiết.** Chỉ tính tình tiết có trong danh mục của Điều 9, Điều 10 Luật (và tình tiết khác Chính phủ quy định). Tình tiết đã được quy định là hành vi vi phạm thì không tính là tăng nặng (Điều 10 khoản 2). Vi phạm nhiều lần, tái phạm: đọc thêm Điều 8 Nghị định 118/2021/NĐ-CP đã sửa đổi để biết khi nào tính là tăng nặng, khi nào xử từng hành vi.
4. **Áp nguyên tắc** của Điều 9 Nghị định 118/2021/NĐ-CP (bản sửa đổi): mức trung bình của khung là điểm xuất phát; mỗi tình tiết giảm nhẹ giảm trừ một tình tiết tăng nặng; còn lại một tình tiết thì mức nằm trong khoảng giữa mức trung bình và mức tối thiểu (hoặc tối đa); còn từ hai tình tiết trở lên thì lấy đúng mức tối thiểu (hoặc tối đa). Gọi `calculate_fine_level` để có số.
5. **Kiểm tra quy định riêng.** Điều 9 cho phép nghị định của lĩnh vực có nguyên tắc riêng; nếu có, quy định đó được áp dụng và kết quả của công cụ chỉ để đối chiếu.
6. **Kiểm tra trần và thẩm quyền.** Mức phạt không vượt mức tối đa của lĩnh vực (Điều 24 Luật) và phải nằm trong thẩm quyền của chức danh ra quyết định (quy trình C).

## Công cụ không quyết định thay người có thẩm quyền

- Có đúng hành vi và đúng khoản hay không.
- Tình tiết có được chấp nhận hay không (cần chứng cứ, biên bản ghi nhận).
- Mức cụ thể khi kết quả là một khoảng.
- Hình thức xử phạt bổ sung, biện pháp khắc phục hậu quả, trừ điểm giấy phép lái xe (giao thông).

## Lỗi hay gặp

- Lấy mức tối đa của khung làm "mức phạt" khi không có tình tiết tăng nặng nào.
- Nhân hệ số tổ chức hai lần (khung đã ghi cho tổ chức mà vẫn nhân thêm).
- Dùng khung của nghị định đã hết hiệu lực (xem bản đồ ở `02-ban-do-nghi-dinh.md`).
- Cộng gộp nhiều hành vi thành một khung: mỗi hành vi bị xử phạt riêng (Điều 3 Luật).
