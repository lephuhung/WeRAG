# Nhiều máy chủ kết nối nhau: máy chủ chính giữ pháp luật trung ương, máy chủ tỉnh hỏi lên

- Ngày: 2026-11-09.
- Trạng thái (2026-11-09): mã các khối A–E đã xong trên nhánh `feat/federation`, đã thử trên cặp hai máy (mục 10). Chưa merge vào nhánh dev, chưa push. Giao diện chưa mở thử trên trình duyệt.
- Đối chiếu mã nguồn: nhánh `feat/legal-upload-permission` tại `7e249c36`, schema 192.
- Mọi đường dẫn tính từ gốc repo `WeRAG`.

## 1. Bài toán và các quyết định đã chốt

Máy chủ chính chỉ lo dữ liệu văn bản pháp luật của nhà nước. Sau này mỗi
tỉnh có thể có máy chủ riêng, xử lý văn bản của tỉnh mình; khi câu hỏi liên
quan đến pháp luật trung ương thì máy chủ tỉnh hỏi lên máy chủ chính.

| # | Câu hỏi | Quyết định (2026-11-09) |
|---|---|---|
| Q1 | Câu truy vấn có được rời máy chủ tỉnh không | Được. Hai máy nối qua VPN. Chỉ câu truy vấn tìm kiếm đi lên (mục 6). |
| Q2 | Tỉnh có GPU và LLM riêng không | Có. Tỉnh tự sinh câu trả lời, tự embedding và rerank tài liệu của mình. |
| Q3 | Ai nạp văn bản quy phạm của tỉnh | Tỉnh tự nạp và tự duyệt. |
| Q4 | Mất đường truyền thì sao | Thiết kế giả định có mạng. Khi không hỏi lên được thì **phải cảnh báo rõ**, không cần chạy đủ tính năng ngoại tuyến. |

Hệ quả: không làm chế độ "chép toàn bộ toàn văn về tỉnh". Hướng đi là mô
hình lai: **danh mục pháp lý chép xuống, toàn văn hỏi lên**.

## 2. Kiến trúc

```
┌─────────────────────── Máy chủ chính (không có cấp trên) ───────────────────────┐
│ crawler vbpl.vn trung ương → danh mục pháp lý → 6 KB công khai → SuperAdmin duyệt │
│ API liên máy chủ (chỉ đọc): tìm kiếm · đọc văn bản · xuất danh mục · sức khoẻ      │
└───────────────▲──────────────────────────────────────────────┬──────────────────┘
   câu truy vấn  │  (VPN, khoá riêng từng tỉnh)                 │ danh mục + danh sách
   yêu cầu bổ    │                                              │ văn bản đang có toàn văn
   sung văn bản  │                                              ▼ (một chiều, hằng đêm)
┌────────────────┴──────────────── Máy chủ tỉnh A ────────────────────────────────┐
│ LLM + embedding + rerank riêng · người dùng, Tổ chức, hội thoại, tệp của tỉnh    │
│ crawler vbpl.vn `--province` → dòng danh mục của tỉnh → KB công khai của tỉnh    │
│ mọi lượt tìm tri thức = kho của tỉnh ∥ kho trung ương → rerank chung tại tỉnh    │
└──────────────────────────────────────────────────────────────────────────────────┘
```

Nguyên tắc:

1. **Mỗi máy chủ có nhiều nhất một cấp trên.** Máy chủ chính không có. Các
   tỉnh không thấy nhau.
2. **Máy chủ chính là dịch vụ dữ liệu.** Nó tìm kiếm, cho đọc và cấp danh
   mục; nó **không chạy LLM** cho tỉnh (không dùng công cụ `ask`). Tải LLM
   và token nằm ở tỉnh.
3. **Mã quyết định việc hỏi lên, không phải mô hình.** Mọi lượt tìm tri
   thức ở tỉnh đều chạy song song hai kho. Không thêm công cụ riêng để mô
   hình tự chọn (Qwen đã nhiều lần bỏ qua quy tắc trong prompt).
4. **Một người duyệt cho mỗi dòng.** Dòng danh mục trung ương chỉ đọc ở
   tỉnh, SuperAdmin máy chủ chính là người duyệt duy nhất. SuperAdmin tỉnh
   chỉ duyệt văn bản của tỉnh.
5. **Hợp đồng hẹp, có phiên bản.** Hai máy trao đổi câu truy vấn dạng văn
   bản và đoạn văn dạng JSON, nên không bị khoá mô hình embedding hay phiên
   bản schema của nhau.

### Vì sao chép danh mục xuống mà không hỏi lên luôn

| Dữ liệu (đo trên dev) | Quy mô | Cách xử lý |
|---|---|---|
| `legal_documents` | 47.541 dòng, 31 MB | chép xuống |
| `legal_document_relations` | 131.781 dòng, 35 MB | chép xuống |
| `legal_document_links` (văn bản nào đang có toàn văn) | 11.107 dòng, 5 MB | chép xuống dạng rút gọn |
| chunk của 6 KB công khai | 393.309 chunk, 279 MB chữ, chưa kể vector | hỏi lên |
| `legal_provision_links` (sửa đổi theo Điều, lời văn hiện hành) | 21.350 dòng | ở lại máy chủ chính, kết quả trả kèm đoạn văn |

- Các cổng bằng mã gọi danh mục nhiều lần mỗi lượt: cổng số hiệu, thẻ chọn
  văn bản, cổng câu hỏi rộng, `check_legal_status`,
  `find_related_legal_documents` (`interfaces.LegalCatalogService`). Gọi
  qua mạng mỗi lần sẽ chậm, và mất mạng là mất luôn cảnh báo hết hiệu lực.
- Văn bản của tỉnh có quan hệ "căn cứ", "hướng dẫn" tới văn bản trung ương.
  Cần đầu kia của quan hệ nằm tại chỗ để nối và để cảnh báo khi căn cứ hết
  hiệu lực (mục 7, giai đoạn 4).
- Khoá của danh mục là **id vbpl.vn**, ổn định trên mọi máy chủ. Id tài
  liệu và id chunk thì mỗi máy một kiểu, nên không chép.

## 3. Hợp đồng liên máy chủ (phía máy chủ chính)

REST dưới `/api/v1/federation/…`, không dùng MCP. Lý do: máy chủ tỉnh cần
ứng viên có cấu trúc (`types.SearchResult` đã có thẻ JSON) để rerank chung;
kết quả MCP là văn bản viết cho mô hình đọc.

| Phương thức | Việc | Ghi chú |
|---|---|---|
| `POST /federation/search` | `query`, `mode`, `limit` → danh sách đoạn văn | Chạy nguyên `SearchKnowledgeTool` trên các KB công khai, **có** `WithLegalCatalog` và `WithCurrentWording`. Đường MCP hiện nay (`internal/mcpserver/tools_retrieve.go`, `runSearchKnowledgeWithFilter`) không gắn hai phần này, nên không tái dùng nguyên. Trả kèm cờ thay thế, ghi chú văn bản liên quan, lời văn hiện hành, `legal_document_id` của từng đoạn. |
| `GET /federation/documents/{id}` | đọc văn bản theo trang, có `query` để nhảy tới Điều | Bọc `ReadDocumentTool` và tra cứu theo Điều/Khoản. |
| `GET /federation/catalogue/documents`, `…/relations`, `…/holdings` | **chụp toàn bộ** danh mục, quan hệ, danh sách văn bản có toàn văn; phân trang theo khoá (`after`, `limit`) | Không dùng "thay đổi từ mốc thời gian": trình nhập danh mục ghi lại cả bảng quan hệ mỗi đêm (131.781 dòng đều mang ngày nhập gần nhất) và chạm `updated_at` hàng loạt, nên mốc thời gian không tin được. Cả bản chụp chỉ vài MB khi nén; tỉnh tải hết rồi **chỉ ghi phần khác biệt**, dòng không còn ở cấp trên thì xoá. |
| `POST /federation/requests` | tỉnh báo một số hiệu trung ương chưa có | Vào hàng `legal_document_requests` của SuperAdmin máy chủ chính. Luồng ghi duy nhất đi lên. |
| `GET /federation/health` | phiên bản hợp đồng, thời điểm đồng bộ vbpl gần nhất | Tỉnh dùng để hiện trạng thái kết nối. |

Quy tắc của hợp đồng:

- **Phiên bản**: phản hồi mang `contract_version`. Chỉ thêm trường, không
  đổi nghĩa trường cũ. Nâng cấp máy chủ chính trước, tỉnh sau.
- **Xác thực**: mỗi tỉnh một khoá chỉ đọc, chỉ thấy KB công khai, có giới
  hạn tần suất riêng. Không cấp khoá của tổ chức nền tảng có quyền nạp. Ưu
  tiên tái dùng khoá API theo capability sẵn có; kiểm tra lại khi làm.
- **Viết tắt**: tỉnh đã giải viết tắt trước khi gửi (`ResolveToolQuery`),
  nên máy chủ chính tìm theo nguyên văn, không chặn bằng cổng viết tắt lần
  nữa.
- **Nhật ký**: máy chủ chính ghi mã tỉnh, thời gian, độ trễ, số kết quả.
  Nội dung câu truy vấn chỉ ghi khi bật gỡ lỗi.
- Không có đường nào để tỉnh ghi vào danh mục hay KB công khai của máy chủ
  chính.

## 4. Việc phía máy chủ tỉnh

### 4.1 Cấu hình và đồng bộ danh mục

- Cài đặt hệ thống `federation.upstream_url`, `federation.upstream_key` (che
  như `billing.webhook_secret`), `federation.timeout_ms`. Trống = máy chủ
  độc lập, hành vi y như hiện nay.
- Job đồng bộ hằng đêm (sau giờ máy chủ chính nhập vbpl, 02:30) và nút
  "đồng bộ ngay": tải bản chụp `/federation/catalogue/*`, so với dòng
  `upstream` đang có, ghi phần khác biệt vào `legal_documents` và
  `legal_document_relations` trong một giao dịch.
- **Cột nguồn gốc** trên hai bảng danh mục (`origin`: `local` hoặc
  `upstream`), một migration. Đồng bộ không bao giờ đụng dòng `local`;
  trang duyệt của tỉnh không cho sửa dòng `upstream`.
- Bảng mới nhỏ lưu "văn bản trung ương nào đang có toàn văn và id tài liệu
  của nó trên máy chủ chính". Nhờ nó `Related`/`ExpandRelated` đánh dấu
  đúng "có toàn văn" và `read_document` biết gọi lên đâu.
- Trùng id: văn bản thuộc đơn vị hành chính của tỉnh thì bản của tỉnh
  thắng; còn lại bản từ cấp trên thắng.

### 4.2 Tìm kiếm gộp

Có hai đường truy hồi, phải sửa cả hai bằng một thành phần dùng chung:

- trợ lý: `SearchKnowledgeTool.Execute` (`internal/agent/tools/search_knowledge.go`),
  ngay sau `concurrentSearchByTargets`;
- hỏi đáp thường: `internal/application/service/chat_pipeline/search.go`.

Trình tự: tìm kho tỉnh và gọi `/federation/search` **song song** → gộp ứng
viên → bỏ trùng theo `legal_document_id` + Điều (tỉnh có thể giữ bản sao
một văn bản trung ương trong KB riêng) → rerank chung bằng mô hình của tỉnh
→ MMR → cắt theo `limit` như cũ. Điểm số của hai máy không so được với
nhau, nên bước rerank chung là bắt buộc; khi không có rerank thì trộn theo
thứ hạng.

Máy chủ chính vẫn rerank phần của mình trước khi trả. Rerank hai lần trên
khoảng mười đoạn là rẻ, đổi lại tái dùng được nguyên công cụ hiện có và
phần mở rộng quan hệ pháp lý tính đúng tại nơi có dữ liệu.

Số đoạn đưa cho mô hình không đổi, nên ngân sách ngữ cảnh không tăng.

### 4.3 Đọc văn bản và trích dẫn

- Kết quả từ cấp trên mang id có tiền tố nguồn (ví dụ `tw-<uuid>`), đi qua
  `normalize_id.go`. `read_document` và `search_document_section` thấy tiền
  tố thì gọi `/federation/documents/{id}`; lưu đệm theo id và thời điểm cập
  nhật của văn bản.
- Giao diện: nguồn trích dẫn mang nhãn "Kho pháp luật trung ương". Người
  dùng mở văn bản **qua máy chủ tỉnh**; trình duyệt không gọi thẳng máy chủ
  chính.
- Ghi chú hiệu lực, khối "Lịch sử sửa đổi", lời văn hiện hành của đoạn văn
  trung ương lấy từ phản hồi của máy chủ chính, không tính lại ở tỉnh.

### 4.4 Khi không hỏi lên được (Q4)

- Hết thời gian chờ (mặc định 10 giây — một lượt tìm trên toàn kho trung ương mất 4–5 giây; ban đầu đề xuất 4 giây, quá ngắn khi thử với toàn bộ kho) hoặc lỗi: lượt tìm vẫn trả
  kết quả kho tỉnh, kèm cờ `upstream_unavailable` trong dữ liệu công cụ.
- **Mã chèn câu cảnh báo cố định** vào câu trả lời: chưa tra được kho pháp
  luật trung ương, nội dung dưới đây chỉ dựa trên tài liệu tại tỉnh. Cổng
  căn cứ (`internal/agent/grounding_gate.go`) phải phân biệt "không tìm
  thấy căn cứ" với "không hỏi được cấp trên".
- Ngắt mạch: sau vài lần lỗi liên tiếp thì thôi gọi trong một khoảng ngắn,
  để mỗi lượt không phải chờ hết thời gian.
- Dải thông báo trên giao diện chat và trang trạng thái cho SuperAdmin: lần
  kết nối thành công gần nhất, tuổi của bản danh mục.
- Nhờ danh mục tại chỗ, kiểm tra hiệu lực theo số hiệu vẫn chạy khi mất
  mạng; cảnh báo ghi rõ danh mục cập nhật đến ngày nào.

### 4.5 Văn bản của tỉnh (Q3)

Dùng lại nguyên bộ công cụ đang có, chỉ đổi phạm vi:

- `scripts/legal_catalog/crawl_vbpl.py --province <id đơn vị>` rồi
  `legal-catalog-import -merge` (cả hai cờ đã có trong mã);
- KB công khai của tỉnh thuộc tổ chức nền tảng **của máy chủ tỉnh**, quét
  duyệt pháp lý và trang duyệt như hiện nay;
- đóng gói lại `deploy/vbpl-sync` để chạy theo phạm vi tỉnh.

## 5. Những gì không làm

- Không chép chunk, vector hay bảng sửa đổi theo Điều về tỉnh.
- Không đăng nhập một lần giữa các máy chủ; tài khoản thuộc từng máy.
- Không tính tiền giữa các máy chủ; máy chủ chính chỉ đếm lượt gọi theo
  tỉnh để lo năng lực.
- Không đưa trang wiki danh mục hay đồ thị KB của trung ương xuống tỉnh
  trong đợt đầu.

## 6. Dữ liệu nào đi lên

Chỉ ba thứ: câu truy vấn tìm kiếm đã viết lại, id văn bản cần đọc, số hiệu
văn bản còn thiếu. Không gửi tệp của người dùng, lịch sử hội thoại, id
người dùng hay id phiên.

## 7. Lộ trình

| Giai đoạn | Nội dung | Điều kiện xong |
|---|---|---|
| 0. Thử nhanh, không viết mã | Dựng bản WeRAG thứ hai, đăng ký cổng MCP của dev (nhóm `retrieve` + `legal`) làm dịch vụ MCP | Đo được độ trễ một lượt tìm qua VPN. Chỉ để đo; công cụ MCP đi vòng qua cổng căn cứ và hiệu lực nên không dùng làm sản phẩm. |
| 1. Máy chủ chính | Các đường `/federation/…`, khoá từng tỉnh, giới hạn tần suất, nhật ký | Kiểm thử hợp đồng; kết quả tìm qua API trùng với công cụ trong trợ lý trên cùng câu hỏi. |
| 2. Tỉnh: danh mục | Cài đặt `federation.*`, migration cột `origin`, bảng văn bản có toàn văn, job đồng bộ, trang trạng thái | Máy tỉnh trống đồng bộ xong danh mục; `check_legal_status` trả đúng như máy chủ chính; dòng `local` không bị ghi đè. |
| 3. Tỉnh: tìm kiếm gộp | Thành phần gộp cho cả hai đường truy hồi, đọc văn bản từ xa, nhãn nguồn, cảnh báo mất kết nối | Bộ đánh giá pháp lý và bộ trợ lý văn bản trên cặp hai máy không kém mốc một máy (`baselines/2026-10-18.json`); rút dây mạng thì câu trả lời có cảnh báo. |
| 4. Tỉnh: văn bản của tỉnh | Đóng gói crawler theo tỉnh, chuyển yêu cầu bổ sung văn bản lên trên, danh sách "văn bản tỉnh có căn cứ trung ương đã hết hiệu lực" cho SuperAdmin tỉnh | Thử với một tỉnh thật (đã có dữ liệu thử Hà Tĩnh, Nghệ An). |

Môi trường thử: stack WeRAG thứ hai trên máy dev với compose project và
Redis DB riêng, trỏ cấp trên về dev hiện tại.

## 8. Rủi ro

| Rủi ro | Cách giảm |
|---|---|
| Máy chủ chính ngừng thì mọi tỉnh mất kho trung ương | Cảnh báo ở mục 4.4; về sau cân nhắc máy dự phòng cho máy chủ chính (đã có sao lưu WAL). |
| Mỗi lượt tìm thêm một chặng mạng | Gọi song song với kho tỉnh, có thời gian chờ và ngắt mạch; đo ở giai đoạn 0. |
| Lệch phiên bản giữa hai máy | Hợp đồng chỉ thêm trường; nâng máy chủ chính trước; `/federation/health` báo phiên bản. |
| Xếp hạng lẫn lộn giữa văn bản tỉnh và trung ương | Rerank chung tại tỉnh; đo bằng bộ đánh giá ở giai đoạn 3. |
| Trùng văn bản ở hai kho | Bỏ trùng theo `legal_document_id` + Điều trước khi rerank. |
| Mô hình chép sai id có tiền tố | Chuẩn hoá trong `normalize_id.go`; kiểm thử riêng. |
| Tải máy chủ chính tăng theo số tỉnh | Giới hạn tần suất theo khoá; máy chủ chính chỉ cần embedding và rerank, không cần LLM. |

## 9. Danh sách thực hiện

Cách làm: Opus 5.5 viết mã từng khối trong worktree
`/home/WeRAG-wt/federation` (nhánh `feat/federation`, tách từ `7e249c36`),
Fable 5.1 review diff từng khối, sửa xong mới sang khối sau. Không sửa tệp
nào trong `/home/WeRAG` (backend dev tự khởi động lại khi tệp `.go` đổi).
Migration bắt đầu từ `000193`.

| Khối | Việc | Phía | Trạng thái |
|---|---|---|---|
| A1 | Kiểu dữ liệu hợp đồng dùng chung (`internal/types/federation.go`), capability khoá API `federation`, giới hạn tần suất và nhật ký theo khoá | chính | xong, đã review (517f7e23) |
| A2 | `POST /federation/search`: `SearchKnowledgeTool` trên KB công khai, có danh mục pháp lý và lời văn hiện hành, không chặn viết tắt | chính | xong, đã review (517f7e23) |
| A3 | `GET /federation/documents/{id}`: đọc theo trang và nhảy tới Điều/Khoản | chính | xong, đã review (517f7e23) |
| A4 | `GET /federation/catalogue/{documents,relations,holdings}` và `GET /federation/health` | chính | xong, đã review (517f7e23) |
| A5 | `POST /federation/requests`: số hiệu còn thiếu vào hàng `legal_document_requests`, ghi mã tỉnh | chính | xong, đã review (517f7e23) |
| B1 | Cài đặt `federation.upstream_url`, `federation.upstream_key` (che), `federation.timeout_ms`; client gọi cấp trên có thời gian chờ và ngắt mạch | tỉnh | xong, đã review (gộp b753af26) |
| B2 | Migration `000193`: cột `origin` trên `legal_documents`, `legal_document_relations`; bảng văn bản cấp trên có toàn văn | tỉnh | xong, đã review (9dee4118) |
| B3 | Dịch vụ đồng bộ danh mục (hằng đêm + chạy tay), bảo vệ dòng `local`; trình nhập `legal-catalog-import` chỉ thay/xoá dòng `local` | tỉnh | xong, đã review (gộp b753af26) |
| B4 | API trạng thái cho SuperAdmin: kết nối gần nhất, tuổi danh mục, số dòng; `Related`/`ExpandRelated` biết văn bản cấp trên có toàn văn | tỉnh | xong, đã review (gộp b753af26) |
| C1 | Thành phần tìm kiếm gộp dùng chung; gắn vào `SearchKnowledgeTool` (song song, bỏ trùng, rerank chung) | tỉnh | xong, đã review (gộp 5fe2b9ab) |
| C2 | Gắn vào đường hỏi đáp thường (`chat_pipeline/search.go`) | tỉnh | xong, đã review (gộp f7759d8c), kèm cổng khách |
| C3 | Id có tiền tố nguồn; `read_document`, `search_document_section` gọi lên cấp trên; lưu đệm | tỉnh | xong, đã review (gộp 5fe2b9ab) |
| C4 | Cờ `upstream_unavailable`, câu cảnh báo do mã chèn, cổng căn cứ phân biệt hai trường hợp | tỉnh | xong, đã review (gộp 5fe2b9ab) |
| D1 | Giao diện SuperAdmin: cấu hình và trạng thái liên máy chủ, nút đồng bộ ngay (en + vi) | tỉnh | xong, đã review (gộp 3b46a330); chưa mở thử trên trình duyệt |
| D2 | Giao diện chat: nhãn "Kho pháp luật trung ương" trên trích dẫn, mở văn bản qua máy chủ tỉnh, dải cảnh báo mất kết nối | tỉnh | xong, đã review (gộp fe5c731b); chưa mở thử trên trình duyệt |
| D3 | Trang duyệt pháp lý: dòng `upstream` chỉ đọc | tỉnh | xong, đã review (backend 96c51f2a, giao diện 9b336bab); chưa mở thử trên trình duyệt |
| E1 | Chuyển yêu cầu bổ sung văn bản trung ương lên cấp trên | tỉnh | xong, đã review (gộp b753af26) |
| E2 | Danh sách "văn bản của tỉnh có căn cứ trung ương đã hết hiệu lực" cho SuperAdmin tỉnh | tỉnh | xong, đã review (96c51f2a) |
| E3 | Đóng gói `deploy/vbpl-sync` theo phạm vi tỉnh (`--province`, `-merge`) | tỉnh | xong, đã review (9dee4118) |
| F1 | Thử hai máy trên dev: stack thứ hai (compose project, DB, Redis riêng) trỏ cấp trên về dev; đo độ trễ | cả hai | xong 2026-11-09: hai bản backend thử trên máy dev, kết quả ở mục 10 |
| F2 | Chạy bộ đánh giá pháp lý và bộ trợ lý văn bản trên cặp hai máy, so với mốc một máy; thử rút kết nối | cả hai | xong 2026-11-09 trên kho đầy đủ: đánh giá A/B và thử trình duyệt, kết quả ở mục 12 |

Ngoài bảng: các công cụ pháp lý và ghi chú duyệt nhận biết toàn văn ở cấp trên — xong, đã review (b7b7f761).

GitNexus `detect_changes` so với `7e249c36`: 315 symbol thay đổi trong 155 tệp, 11 luồng bị ảnh hưởng, mức rủi ro **high** (do `NormalizeAPIKeyCapability` thêm một nhánh và `NewRouter` thêm đăng ký route).

Thứ tự: A → B → C → D → E → F. Mỗi khối xong khi: `go build ./...` và
kiểm thử liên quan qua, Fable review không còn phát hiện mức cao.

## 10. Kết quả thử trên cặp hai máy (2026-11-09)

Hai bản backend dựng từ nhánh `feat/federation` (`13af6c12`) trên máy dev,
cơ sở dữ liệu và Redis riêng (`werag_central` :18083, `werag_province`
:18082; chi tiết và lệnh dọn ở `/home/orca/werag-fed/STATE.md`). Máy chủ
chính thử có toàn bộ danh mục (47.541 văn bản, 131.781 quan hệ) và 10 văn
bản luật thật trong một KB công khai.

| Việc thử | Kết quả |
|---|---|
| Khoá `federation`: chỉ gọi được `/federation/*`; không trộn quyền; tổ chức khác bị từ chối; giới hạn tần suất | đạt |
| Tìm kiếm, đọc văn bản (id tài liệu, id chunk, `section`, `query`), bản chụp danh mục, sức khoẻ, yêu cầu bổ sung | đạt |
| Đồng bộ lần đầu tự chạy sau khi cấu hình; mọi cột của 47.541 dòng khớp (kể cả cột ngày); chạy lại không ghi dòng nào | đạt (6 giây; chạy lại 3 giây) |
| Dòng và quan hệ `local` của tỉnh còn nguyên sau đồng bộ lại | đạt |
| Trợ lý trên máy tỉnh trả lời từ luật chỉ có ở máy chủ chính, trích dẫn `tw-…`, lời văn hiện hành | đạt |
| `read_document` qua máy chủ tỉnh; `/upstream/documents`, `/upstream/status` | đạt |
| Đường hỏi đáp thường: hỏi lên, gộp, trích dẫn | đạt |
| Tắt máy chủ chính: lượt vẫn xong, có câu cảnh báo (đúng một lần), ngắt mạch sau 3 lỗi, bật lại thì hết cảnh báo | đạt trên cả hai đường |
| Trạng thái kết nối tự phục hồi sau khi máy chủ chính trở lại | đạt (sau khi sửa) |
| Yêu cầu bổ sung văn bản chuyển lên trên, không kèm danh tính người dùng | đạt |
| Nhật ký máy chủ chính không chứa câu truy vấn của tỉnh | đạt (sau khi sửa: bộ ghi nhật ký HTTP từng in cả thân yêu cầu) |

Thời gian (cùng một máy, chưa qua VPN): một lượt `/federation/search`
1,0–1,5 giây; lượt chat gộp 7–8 giây; chờ 4,8 giây khi máy chủ chính treo,
sau đó ngắt mạch.

Các mục chưa thử ở vòng này (giao diện, đánh giá, chế độ tỉnh của crawler)
đã làm ở vòng hai, xem mục 12.

## 11. Dựng một máy chủ tỉnh mới

Máy chủ tỉnh là một bản cài mới. Những thứ dưới đây trên dev có sẵn do lịch
sử, bản cài mới phải làm tay:

1. **Migration**: chạy đủ đến `000195`. `000194` sửa lỗi cài mới: trước đó
   hồ sơ cấu hình chiếm id 10000 và tổ chức nền tảng không được tạo;
   `000195` thêm chỉ mục tra tên văn bản (`legal_documents`) — cần cho cả
   máy chủ chính.
2. **SuperAdmin đầu tiên**: đặt `WEKNORA_BOOTSTRAP_SYSTEM_ADMIN_EMAIL`, đăng
   ký tài khoản đó, khởi động lại; tài khoản thành quản trị của tổ chức
   nền tảng 10000.
3. **Mô hình**: khai báo LLM, embedding và rerank (tệp
   `config/builtin_models.yaml` hoặc `BUILTIN_MODELS_CONFIG`).
4. **Trợ lý có sẵn chưa có mô hình chat**: gán `model_id` và
   `rerank_model_id` cho `builtin-smart-reasoning` (trợ lý tra cứu công
   khai lấy theo nó). Thiếu bước này mọi lượt chat báo "chat model is not
   configured".
5. **Phía máy chủ chính**: tạo cho tỉnh một khoá API **trong tổ chức nền
   tảng** với quyền "Liên máy chủ" (khoá phạm vi nền tảng bị từ chối); cần
   ít nhất một mô hình rerank ở tổ chức nền tảng hoặc đặt
   `federation.rerank_model_id`.
6. **Phía tỉnh**: trang "Liên máy chủ" → nhập địa chỉ máy chủ chính và
   khoá, bấm kiểm tra kết nối; lần đồng bộ danh mục đầu tự chạy trong
   khoảng một phút. Thời gian chờ để mặc định 10000 ms (một lượt tìm
   trên toàn kho trung ương mất 4–5 giây); qua VPN chậm thì tăng lên.
7. **Văn bản của tỉnh**: đặt `VBPL_PROVINCE_IDS` cho container `vbpl-sync`
   (crawl `--province`, nhập `-merge -province-mode`); tạo KB công khai của
   tỉnh và nạp như ở máy chủ chính.
8. **Thứ tự nâng cấp**: máy chủ chính trước, tỉnh sau. Trình nhập danh mục
   bản mới đọc cột `origin`, nên phải chạy migration `000193` trước lần
   `vbpl-sync` kế tiếp.

## 12. Vòng thử thứ hai: kho đầy đủ, đánh giá A/B, trình duyệt (2026-11-09)

Bố trí: máy chủ chính thử chạy trong container `WeKnora-central-test` trên
mạng nội bộ của stack (cổng 127.0.0.1:18083), cơ sở dữ liệu `werag_central`
chứa **toàn bộ kho công khai** chép chỉ đọc từ dev (6 KB, 10.930 văn bản,
294.702 chunk); máy tỉnh thử là tiến trình trên host (:18082), không có văn
bản trung ương nào tại chỗ. Bản build cuối: `f65d2093`.

### 12.1 Lỗi chỉ lộ ra trên kho đầy đủ (đã sửa)

| Lỗi | Sửa |
|---|---|
| Một lượt `/federation/search` mất 4,2–4,9 giây, vượt thời gian chờ mặc định 4 giây: mọi lượt thành "mất kết nối" | Mặc định `federation.upstream_timeout_ms` = 10000 |
| Tra tên văn bản quét toàn bảng danh mục, 13 lần mỗi lượt tìm (≈1,5 giây), trên mọi máy chủ | Migration `000195` (chỉ mục trigram) + nhớ kết quả trong một lượt; lượt tìm còn 2,1–2,7 giây |
| `search_document_section` theo số hiệu/tên chỉ tìm tại chỗ: tỉnh không đọc được "Điều N của văn bản X" ở kho trung ương | Tra danh mục + danh sách toàn văn cấp trên rồi đọc qua cấp trên |
| Mất kết nối, không lượt tìm nào có kết quả: mô hình trả lời theo trí nhớ kèm trích dẫn bịa (Điều 8, số hiệu không tồn tại) | Cổng căn cứ thay bằng câu cố định, không phụ thuộc `GroundingRequired` |
| Tra hiệu lực chỉ theo tên sinh thẻ lựa chọn rỗng (lỗi có sẵn) | Không gắn thẻ khi không có số |

### 12.2 Đánh giá A/B

A = hỏi thẳng máy chủ chính (hành vi máy đơn lẻ), B = hỏi qua máy tỉnh. Cùng
bản build, cùng mô hình, cùng cấu hình trợ lý. Chạy tuần tự. Bộ câu hỏi, mã
chạy và kết quả thô: `/home/orca/werag-fed/eval/` (báo cáo
`results/report.md`).

| Bộ | Chỉ số | A | B |
|---|---|---|---|
| 40 câu có đáp án là một Điều | văn bản đích trong trích dẫn | 40/40 | 39/40 |
| | đúng Điều | 37/40 | 37/40 |
| | đủ mọi ý chính | 38/40 | 38/40 |
| | thời gian một lượt (10 câu, cùng bản build) | 8,3 s | 9,8 s |
| | thời gian một lượt tìm | 2,3 s | 3,5 s |
| 14 kịch bản tra cứu của trợ lý văn bản (`lookup`, `partial`) | đạt | 14 | 13 |
| 32 tình huống gói pháp luật doanh nghiệp | đạt mọi phép kiểm, trợ lý có gói | 23 | 25 |
| | trợ lý đối chứng | 17 | 20 |

- Câu duy nhất B lệch về văn bản đích (q21) không do liên máy chủ: A trên
  bản mới cũng trả lời y như vậy (luật đích đã bị thay thế).
- Kịch bản B trượt ở bộ thứ hai là phép kiểm bắt nhầm một câu trả lời đúng.
- Chênh lệch ở bộ thứ ba là dao động cách diễn đạt của mô hình trên một lần
  chạy; không trường hợp nào do truy hồi thiếu.
- Trong 44 lượt tìm của B, cả 44 hỏi lên thành công; không có cảnh báo.
  8 lần đọc văn bản trung ương (theo id `tw-` và theo số hiệu) đều thành công.
- 4 kịch bản về từ viết tắt không chạy (từ điển trống trên máy cài mới).
- Hai công tắc "lời văn hiện hành" để mặc định (tắt) ở cả hai phía; chế độ
  bật như trên dev chưa thử qua liên máy chủ.

### 12.3 Ghi nhận khác

- **Năng lực máy chủ chính**: hai lượt tìm đồng thời làm mỗi lượt chậm lên
  gần gấp đôi (truy vấn BM25 ≈1,4 giây mỗi lần trên cơ sở dữ liệu). Nhiều
  tỉnh cùng hỏi thì Postgres của máy chủ chính là điểm nghẽn; cần đo trước
  khi triển khai rộng.
- **LLM lỗi → câu trả lời rỗng** (lỗi có sẵn): đã sửa trên nhánh này theo
  yêu cầu trước khi merge, xem mục 13.
- **Danh mục**: 24/2018/QH14 còn ghi "Còn hiệu lực" dù 116/2025/QH15 đã thay
  thế; 109/2026/TT-BCA ghi "Còn hiệu lực" nhưng 01/7/2027 mới có hiệu lực.
- **Crawler chế độ tỉnh**: đã kiểm lệnh `sync.sh` dựng ra (crawl
  `--province`, nhập `-merge -province-mode`, tiền tố lưu trữ riêng) và nhập
  150 văn bản thật của Hà Tĩnh, Nghệ An (1.400 quan hệ tới văn bản trung
  ương, còn nguyên sau đồng bộ lại). Chưa chạy crawl thật trong container.
- **Trình duyệt**: trang "Liên máy chủ", quyền khoá API, trang duyệt, chat
  (nhãn, ngăn tham chiếu, bảng đọc văn bản, cảnh báo) đã thử trên 1440×900 và
  390×844; ảnh ở `/home/orca/werag-fed/ui/shots/`.

## 13. LLM lỗi không còn thành câu trả lời rỗng (2026-11-09)

Lỗi có sẵn, lộ ra khi LLM dùng chung trả 500 giữa đợt đánh giá: lượt kết
thúc HTTP 200 với câu trả lời rỗng, lưu như một câu trả lời bình thường.

- **Nguyên nhân**: đường trợ lý luôn phát sự kiện hoàn tất trước sự kiện
  lỗi, luồng SSE đóng ở hoàn tất; đường hỏi đáp thường không lưu trạng thái
  lượt lỗi nên tải lại trang cố nối lại và phát lỗi thô.
- **Sau khi sửa**: lượt kết thúc bằng thông báo do mã viết, gửi trước sự
  kiện hoàn tất (`types/turn_failure.go`): "Mô hình ngôn ngữ đang gặp sự
  cố…", hoặc "Đã tìm được kết quả tra cứu nhưng…" khi công cụ đã trả kết
  quả, hoặc giữ phần đã hiện kèm ghi chú bị gián đoạn. Tin nhắn mang dấu
  `execution_context.turn_failure`; lượt lỗi không vào ngữ cảnh lượt sau,
  không lập chỉ mục, không sinh gợi ý, không ghi bộ nhớ. Nguyên nhân kỹ
  thuật chỉ vào nhật ký. Hạn mức không đổi (lượt hỏi vẫn đếm lúc gửi).
- **Giao diện**: thông báo theo ngôn ngữ giao diện; lượt lỗi chỉ còn nút
  tạo lại; tạo lại thay thế cặp câu hỏi + thông báo cũ (xoá hai tin nhắn rồi
  gửi lại), trừ khi câu hỏi có tệp/đoạn chọn/@ thì gửi lại như cũ.
- **Đã thử**: máy tỉnh thử với LLM trỏ vào cổng đóng — API (cả hai đường,
  dấu trong cơ sở dữ liệu, không lộ địa chỉ, lượt sau không mang lượt hỏng)
  và trình duyệt (hiển thị, tải lại, tiếng Anh, thử lại tại chỗ, bấm đúp);
  khôi phục LLM thì lượt hỏi chạy bình thường. Trường hợp đứt giữa chừng mới
  qua kiểm thử tự động.
- **Lưu ý khi gộp nhánh `fix/degenerate-final-answer`**: xung đột một khối
  trong `internal/agent/engine.go` (nhánh xử lý phản hồi rỗng); giữ bản của
  nhánh này và giữ `emitFixedAnswer` của nhánh kia.
