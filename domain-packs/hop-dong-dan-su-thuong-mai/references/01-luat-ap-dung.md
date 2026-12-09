> Bình luận tham khảo — không phải căn cứ. Số hiệu, hiệu lực, mức trần, lãi suất và thời hạn phải tra trong kho tri thức (`search_knowledge`, `check_legal_status`, `find_related_legal_documents`).

# 01 — Xác định luật áp dụng cho hợp đồng

## Ba tầng văn bản

| Tầng | Văn bản | Dùng khi |
|---|---|---|
| Luật chung | Bộ luật Dân sự 91/2015/QH13 (phần hợp đồng, nghĩa vụ, bảo đảm, thời hiệu) | Mọi hợp đồng dân sự; phần luật chuyên ngành không quy định |
| Luật về hoạt động thương mại | Luật Thương mại 36/2005/QH11 | Ít nhất một bên là thương nhân và hoạt động nhằm mục đích sinh lợi (mua bán hàng hóa, cung ứng dịch vụ, đại lý, gia công thương mại…) |
| Luật chuyên ngành | Luật Nhà ở 27/2023/QH15, Luật Kinh doanh bất động sản 29/2023/QH15, Luật Bảo vệ quyền lợi người tiêu dùng 19/2023/QH15, Luật Giao dịch điện tử 20/2023/QH15, Luật Trọng tài thương mại 54/2010/QH12 | Đối tượng hoặc cách giao kết thuộc lĩnh vực đó |

Cách đọc: luật chuyên ngành quy định thì theo luật chuyên ngành; không quy định thì quay về Bộ luật Dân sự. Ví dụ quan hệ phạt vi phạm: Điều 418 Bộ luật Dân sự cho các bên tự thỏa thuận mức phạt "trừ trường hợp luật liên quan có quy định khác" — vì vậy với hợp đồng thương mại phải đọc thêm Điều 301 Luật Thương mại.

## Câu hỏi để phân loại

1. Các bên là ai? Cá nhân không kinh doanh, hộ kinh doanh, doanh nghiệp, người tiêu dùng.
2. Mục đích giao dịch: tiêu dùng, sinh hoạt hay kinh doanh sinh lợi?
3. Đối tượng: hàng hóa, dịch vụ, nhà ở, công trình, quyền sử dụng đất, tiền vay?
4. Giao kết bằng cách nào: giấy, thư điện tử, nền tảng trực tuyến, hợp đồng theo mẫu?
5. Có yếu tố nước ngoài không? Nếu có → ngoài phạm vi cẩm nang (xem `06`).

## Lưu ý về Luật Thương mại (mốc 09/12/2026)

- Danh mục ghi Luật Thương mại 36/2005/QH11 "hết hiệu lực một phần" (một số điều đã được sửa, bãi bỏ). Tra đúng điều cần dùng bằng `check_legal_status` và `find_related_legal_documents`.
- Luật 27/2026/QH16 sửa đổi Luật Thương mại đã được thông qua nhưng **chưa có hiệu lực** tại mốc của cẩm nang. Theo Điều 5 và Điều 6 của luật này (đọc lại trong kho tri thức trước khi trả lời):
  - luật có hiệu lực theo lộ trình; nội dung bãi bỏ các mục về hợp đồng mua bán hàng hóa, dịch vụ và chương chế tài của Luật Thương mại (khoản 11 Điều 1) có mốc hiệu lực riêng, muộn hơn;
  - hợp đồng giao kết hợp pháp trước mốc đó tiếp tục theo pháp luật tại thời điểm giao kết, kể cả thời hiệu, trừ khi các bên thỏa thuận khác; hợp đồng giao kết sau mốc đó theo Bộ luật Dân sự.
- Hệ quả khi soạn hợp đồng dài hạn hôm nay: điều khoản phạt, lãi chậm trả, thời hiệu nên ghi rõ, không chỉ dẫn chiếu chung "theo Luật Thương mại", và nêu mốc chuyển tiếp với người dùng.

## Khi nào dẫn chiếu Nghị quyết 01/2019/NQ-HĐTP

Đây là hướng dẫn của Hội đồng Thẩm phán Tòa án nhân dân tối cao về lãi, lãi suất, phạt vi phạm: dùng để hiểu cách tòa tính lãi trong hợp đồng vay (Điều 5, Điều 6), xử lý lãi vượt giới hạn (Điều 9), lãi chậm trả trong thương mại (Điều 11), nguyên tắc chỉ xử lý một lần mỗi hành vi không trả nợ đúng hạn (Điều 12) và lãi sau khi có bản án (Điều 13).
