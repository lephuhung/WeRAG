# vbpl-sync — đồng bộ danh mục văn bản pháp luật từ vbpl.vn

Container chạy `sync.sh` theo lịch (`VBPL_SYNC_CRON`, mặc định 02:30 giờ VN):

1. thư mục làm việc `/work` trống → khôi phục từ MinIO;
2. `crawl_vbpl.py`: liệt kê toàn bộ văn bản trung ương, chỉ tải lại văn bản mới
   hoặc thay đổi (metadata, toàn văn HTML trừ văn bản hết hiệu lực toàn bộ,
   quan hệ);
3. `legal-catalog-import`: nạp vào `legal_documents` / `legal_document_relations`;
4. `mc mirror` thư mục làm việc lên MinIO (`$VBPL_S3_BUCKET/$VBPL_S3_PREFIX`).

Dữ liệu nằm ở bucket riêng `werag-vbpl` (prefix `vbpl/`) trên MinIO dùng chung
10.10.0.123, user `werag-vbpl` toàn quyền trên riêng bucket này (tạo 2026-10-12
bằng tài khoản admin MinIO của inventory, như `provision_backup_storage.py`).
Đây là dữ liệu dùng chung, không phải backup: không object lock, được xoá
(`VBPL_S3_REMOVE=1`). Không có `VBPL_S3_*` thì compose rơi về khoá backup
(chỉ ghi thêm, phải để `VBPL_S3_REMOVE=0`).

```bash
# build + chạy
sudo docker compose --profile vbpl-sync up -d --build vbpl-sync
# chạy một lần ngay
sudo docker exec WeKnora-vbpl-sync sync.sh
# log
sudo docker logs -f WeKnora-vbpl-sync
```

Biến `.env` (đều tuỳ chọn; mặc định theo `BACKUP_S3_*`): `VBPL_S3_ENDPOINT`,
`VBPL_S3_BUCKET`, `VBPL_S3_PREFIX`, `VBPL_S3_ACCESS_KEY`, `VBPL_S3_SECRET_KEY`,
`VBPL_S3_REMOVE=1` (xoá trên MinIO HTML của văn bản đã hết hiệu lực; cần khoá
có quyền xoá — khoá backup chỉ ghi thêm), `VBPL_SYNC_CRON`, `VBPL_SYNC_ON_START=1` (chạy ngay khi khởi động),
`VBPL_WORK_DIR` (thư mục host, mặc định `/home/orca/data/vbpl`),
`VBPL_UID`/`VBPL_GID` (chủ thư mục đó), `VBPL_CRAWL_ARGS` (thêm tham số crawler),
`VBPL_PROVINCE_IDS` (chế độ tỉnh, xem dưới). `VBPL_S3_PREFIX` mặc định `werag/vbpl`;
ở chế độ tỉnh luôn được thêm đuôi `-province-<id>…`.

## Chế độ tỉnh (máy chủ tỉnh, nhiều máy chủ kết nối nhau)

Đặt `VBPL_PROVINCE_IDS` (id đơn vị hành chính trên vbpl.vn, cách nhau bằng
dấu cách hoặc dấu phẩy, ví dụ `VBPL_PROVINCE_IDS="28 30"`):

- crawl chạy `crawl_vbpl.py --province <id>` cho từng id (văn bản địa
  phương của tỉnh, lọc loại và năm như trung ương);
- import chạy `legal-catalog-import -merge -province-mode`: chỉ thay văn bản
  và quan hệ của lần nhập (dòng `origin = local`); danh mục trung ương chép
  từ máy chủ cấp trên (`origin = upstream`) không bị xoá hay ghi đè, trừ
  văn bản mà crawl của tỉnh trả về đầy đủ (văn bản của tỉnh thắng). Quan hệ
  "căn cứ" từ văn bản tỉnh tới văn bản trung ương được nhập;
- dữ liệu crawl nằm ở `/work/province-<id>-<id>` và MinIO prefix
  `<VBPL_S3_PREFIX>-province-<id>-<id>` (mặc định `werag/vbpl-province-<id>-<id>`):
  luôn là prefix anh em của prefix trung ương, không trùng, không nằm bên
  trong (một `mc mirror --remove` trung ương không xoá được), kể cả khi
  `.env` chép từ máy chủ chính có `VBPL_S3_PREFIX`. Đổi danh sách id là đổi
  thư mục và prefix: lần sau crawl lại từ đầu.

Không có `VBPL_PROVINCE_IDS`: hành vi như cũ (trung ương). Trên máy chủ đã
chép danh mục từ cấp trên, importer từ chối import cả bảng (không `-merge`).

Lần crawl đầu tiên khoảng 5 giờ (≈18 nghìn văn bản, ~1 văn bản/giây); các
lần sau chỉ vài phút đến vài chục phút. HTML có ảnh nhúng: vài GB trên MinIO.
