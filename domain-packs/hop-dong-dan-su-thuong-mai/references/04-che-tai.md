> Bình luận tham khảo — không phải căn cứ. Mức trần phạt, lãi suất giới hạn, lãi suất chậm trả phải tra trong kho tri thức; số tiền tính bằng công cụ, không tự nhân chia.

# 04 — Chế tài: phạt vi phạm, lãi chậm trả, bồi thường, hủy bỏ

## Phạt vi phạm

- Bộ luật Dân sự 91/2015/QH13 Điều 418: phạt vi phạm phải được thỏa thuận; mức phạt do các bên thỏa thuận trừ khi luật liên quan quy định khác; chỉ thỏa thuận phạt mà không thỏa thuận "vừa phạt vừa bồi thường" thì bên vi phạm chỉ chịu phạt.
- Hợp đồng thương mại: Luật Thương mại 36/2005/QH11 Điều 301 đặt trần cho mức phạt (tính trên giá trị phần nghĩa vụ hợp đồng bị vi phạm). Tra con số trong kho tri thức; Luật Thương mại hiện không có toàn văn trong một số kho — nếu không tìm được, nói rõ là chưa tra được và hỏi người dùng có văn bản không.
- Nghị quyết 01/2019/NQ-HĐTP Điều 12: với hợp đồng vay, mỗi hành vi không trả nợ đúng hạn chỉ bị xử lý một lần (không cộng cả phạt và lãi quá hạn cho cùng hành vi khi tòa xem xét).

Tính bằng `calculate_contract_penalty`:
- `gia_tri_vi_pham`: giá trị **phần nghĩa vụ bị vi phạm** (ví dụ lô hàng giao chậm), không phải tổng giá trị hợp đồng nếu chỉ một phần bị vi phạm;
- `ty_le_phat`: tỷ lệ trong hợp đồng; phạt theo ngày thì thêm `so_ngay_vi_pham`;
- `muc_tran` + `can_cu_tran` khi luật áp dụng có trần; `khong_ap_dung_tran` chỉ khi đã tra và luật áp dụng không đặt trần.

## Lãi chậm trả

- Bộ luật Dân sự Điều 357: chậm trả tiền thì trả lãi trên số tiền chậm trả tương ứng thời gian chậm; lãi suất theo thỏa thuận nhưng không vượt mức của Điều 468 khoản 1; không thỏa thuận thì theo Điều 468 khoản 2.
- Điều 468: lãi suất vay do các bên thỏa thuận trong giới hạn luật định; phần vượt không có hiệu lực. Tra con số trong kho tri thức (có thể được điều chỉnh).
- Luật Thương mại Điều 306: lãi chậm trả trong thương mại; Nghị quyết 01/2019/NQ-HĐTP Điều 11 hướng dẫn cách tòa xác định lãi suất nợ quá hạn trung bình trên thị trường để áp dụng điều này.
- Nghị quyết 01/2019/NQ-HĐTP Điều 5, Điều 6: cách tính lãi trong hạn, lãi quá hạn, lãi trên nợ lãi của hợp đồng vay và cách xác định thời gian chậm trả; Điều 9: lãi vượt giới hạn được trừ vào nợ gốc, còn thừa thì trả lại; Điều 13: lãi sau khi có bản án.

Tính bằng `calculate_late_payment_interest`: số tiền, số ngày chậm, lãi suất **năm**, số ngày cơ sở của năm theo hợp đồng (Nghị quyết 01/2019/NQ-HĐTP không ấn định; không có thì hỏi), tùy chọn `lai_suat_gioi_han` + `can_cu_gioi_han`. Công cụ tính lãi đơn; lãi trên nợ lãi (nếu luật và hợp đồng cho phép) phải tính riêng từng khoản.

## Bồi thường thiệt hại

- Điều 360: bồi thường toàn bộ thiệt hại do vi phạm nghĩa vụ, trừ khi có thỏa thuận hoặc luật quy định khác.
- Điều 419: thiệt hại được bồi thường do vi phạm hợp đồng — lợi ích lẽ ra được hưởng, chi phí phát sinh không trùng lặp, tổn thất tinh thần theo yêu cầu.
- Điều 351: miễn trách nhiệm khi bất khả kháng (trừ thỏa thuận khác) hoặc lỗi hoàn toàn của bên có quyền.
- Người yêu cầu bồi thường cần chứng minh thiệt hại thực tế và mối quan hệ với vi phạm; nên lưu chứng từ ngay từ khi phát sinh.

## Tạm ngừng, đình chỉ, hủy bỏ, đơn phương chấm dứt

- Hủy bỏ (Điều 423): khi vi phạm là điều kiện hủy bỏ đã thỏa thuận, vi phạm nghiêm trọng, hoặc trường hợp luật quy định; phải thông báo; hậu quả theo Điều 427.
- Đơn phương chấm dứt (Điều 428): khi bên kia vi phạm nghiêm trọng hoặc có thỏa thuận/luật quy định; thông báo ngay; chấm dứt sai căn cứ thì bên chấm dứt là bên vi phạm.
- Tạm ngừng, đình chỉ thực hiện hợp đồng trong thương mại: theo các điều chế tài của Luật Thương mại; tra trong kho tri thức (chương này của Luật Thương mại sẽ bị bãi bỏ theo lộ trình của Luật 27/2026/QH16, xem `01`).

## Gợi ý câu trả lời khi người dùng muốn "đòi phạt"

1. Hợp đồng có điều khoản phạt không, tỷ lệ bao nhiêu, tính trên giá trị nào?
2. Luật áp dụng có trần không (dân sự hay thương mại)? Tra và dẫn điều.
3. Gọi công cụ, nêu kết luận theo dòng "Đọc kết quả".
4. Có thỏa thuận vừa phạt vừa bồi thường không? Có thiệt hại chứng minh được không?
5. Thời hiệu còn không (xem Quy trình F)? Gửi văn bản yêu cầu, lưu bằng chứng gửi.
