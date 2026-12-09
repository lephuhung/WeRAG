> Bình luận tham khảo — không phải căn cứ. Tỷ lệ lệ phí, thuế suất, bảng giá, hệ số điều chỉnh phải tra trong kho tri thức.

# 04 — Nghĩa vụ tài chính

## Lệ phí trước bạ nhà đất

- Văn bản: Nghị định 10/2022/NĐ-CP (Điều 7 về giá tính lệ phí, Điều 8 về mức thu), đã được sửa đổi bởi Nghị định 175/2025/NĐ-CP (Điều 1); hướng dẫn tại Thông tư 13/2022/TT-BTC (Điều 3).
- Giá tính (Thông tư 13/2022/TT-BTC Điều 3): giá đất = diện tích × giá trong bảng giá đất của tỉnh; giá nhà = diện tích sàn × giá xây dựng mới theo Ủy ban nhân dân tỉnh × tỷ lệ chất lượng còn lại. Giá trong hợp đồng cao hơn giá do Ủy ban nhân dân tỉnh ban hành thì tính theo giá hợp đồng; thấp hơn thì tính theo giá của tỉnh. Hợp đồng không tách riêng giá đất và giá nhà thì so sánh tổng.
- Giảm lệ phí có thời hạn: Thông tư 117/2026/TT-BTC (Điều 1) có trường hợp giảm lệ phí trước bạ nhà đất nhận chuyển nhượng, có điều kiện và có thời hạn áp dụng: kiểm tra hiệu lực tại ngày làm hồ sơ; tool không tự trừ khoản giảm.
- Miễn lệ phí (nhà đất giữa người thân trong gia đình…): theo Nghị định 10/2022/NĐ-CP, xét riêng.

## Thuế thu nhập cá nhân từ chuyển nhượng bất động sản

- Luật Thuế thu nhập cá nhân 109/2025/QH15: Điều 2 (người nộp thuế), Điều 4 (thu nhập được miễn: chuyển nhượng giữa vợ chồng, cha mẹ và con, ông bà và cháu, anh chị em ruột…; nhà ở, đất ở duy nhất), Điều 14 (thuế chuyển nhượng bất động sản tính trên giá chuyển nhượng), Điều 18 (thu nhập từ nhận thừa kế, quà tặng là bất động sản).
- Nghị định 253/2026/NĐ-CP: Điều 57 (giá chuyển nhượng làm căn cứ tính thuế; giá đất trong hợp đồng thấp hơn giá của tỉnh hoặc không ghi thì lấy giá của tỉnh), Điều 19 (điều kiện miễn với nhà ở, đất ở duy nhất: thời gian sở hữu, chuyển nhượng toàn bộ…).
- Người bán là người nộp thuế theo luật; các bên có thể thỏa thuận ai đóng tiền, nhưng thỏa thuận không đổi nghĩa vụ trước cơ quan thuế.

## Tool `calculate_property_transfer_costs`

- Đầu vào: giá hợp đồng, diện tích đất, đơn giá đất trong bảng giá, giá trị nhà theo giá của tỉnh, tỷ lệ lệ phí trước bạ (%), thuế suất thuế TNCN (%); tùy chọn giá đất và giá nhà ghi riêng trong hợp đồng. Mọi tỷ lệ phải tra trước trong kho; tool không có giá trị mặc định.
- Tool tính giá làm căn cứ (giá cao hơn giữa hợp đồng và giá nhà nước), lệ phí trước bạ, thuế TNCN và tổng. Không tính: miễn, giảm, thừa kế, quà tặng, phí công chứng, phí thẩm định hồ sơ, phí đo đạc.

## Tiền sử dụng đất khi chuyển mục đích sang đất ở

- Nghị định 103/2024/NĐ-CP Điều 8 (đã được sửa đổi bởi Nghị định 50/2026/NĐ-CP Điều 13): tiền sử dụng đất bằng tiền đất sau chuyển mục đích trừ tiền đất trước chuyển mục đích; kết quả không dương thì không phải nộp. Với đất nông nghiệp được Nhà nước giao không thu tiền: tiền đất trước = diện tích × giá đất nông nghiệp.
- Giá đất: bảng giá đất của tỉnh nhân hệ số điều chỉnh khi Nghị quyết 254/2025/QH15 (Điều 5, Điều 7, Điều 8) và Nghị định 50/2026/NĐ-CP yêu cầu: tra quyết định của tỉnh.
- Đất vườn, ao trong cùng thửa có nhà ở: Nghị quyết 254/2025/QH15 Điều 10 khoản 2 điểm c thu theo tỷ lệ của phần chênh lệch, chia bậc theo hạn mức giao đất ở của tỉnh; Nghị định 50/2026/NĐ-CP Điều 6 hướng dẫn (áp dụng một lần cho hộ gia đình, cá nhân, trên một thửa). Tỷ lệ từng bậc: tra trong kho.
- Tool `calculate_land_use_fee_on_conversion` chỉ nhận hai trường hợp trên. Đất thuê, đất phi nông nghiệp có thời hạn và các nguồn gốc khác dùng công thức theo thời hạn còn lại: hướng dẫn tra Điều 8 và trình bày bằng lời, không tính.
- Miễn, giảm tiền sử dụng đất: Nghị quyết 254/2025/QH15 Điều 10 và các điều về miễn, giảm của Nghị định 103/2024/NĐ-CP; số tiền phải nộp sau miễn, giảm theo Điều 20. Xét riêng, tool không trừ.

## Cách trình bày

Nêu căn cứ từng khoản, dùng khối tính của hệ thống, nhắc kiểm tra miễn giảm; thiếu số liệu thì hỏi hoặc tra trước, không tự lấy mức.
