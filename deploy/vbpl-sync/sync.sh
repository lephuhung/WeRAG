#!/usr/bin/env bash
# Một lần đồng bộ vbpl.vn → danh mục văn bản pháp luật:
#   1. thư mục làm việc trống → khôi phục từ MinIO (state.sqlite, html/…);
#   2. crawl cập nhật thêm (crawl_vbpl.py: chỉ văn bản mới hoặc thay đổi);
#   3. import documents.jsonl / relations.jsonl vào Postgres;
#   4. đẩy thư mục làm việc lên MinIO (mirror; VBPL_S3_REMOVE=1 xoá cả HTML
#      đã gỡ — văn bản chuyển sang hết hiệu lực toàn bộ chỉ còn metadata —
#      cần khoá có quyền xoá, khoá backup chỉ ghi thêm).
#
# Hai chế độ:
#   - trung ương (VBPL_PROVINCE_IDS trống, mặc định): crawl văn bản trung
#     ương, import cả bảng; dữ liệu ở /work, MinIO prefix werag/vbpl.
#   - tỉnh (VBPL_PROVINCE_IDS="<id> <id>…", cách nhau bằng dấu cách hoặc
#     dấu phẩy; id đơn vị hành chính của vbpl.vn): crawl `--province <id>`
#     từng id, import `-merge -province-mode` (chỉ thay dòng và quan hệ của
#     tỉnh, không đụng danh mục trung ương chép từ cấp trên). Dữ liệu ở
#     /work/province-<id>-<id>, MinIO prefix <VBPL_S3_PREFIX>-province-<id>-<id>
#     (mặc định werag/vbpl-province-<id>-<id>): luôn là prefix anh em, không
#     bao giờ trùng hay nằm trong prefix trung ương, kể cả khi .env chép từ
#     máy chủ chính đặt VBPL_S3_PREFIX.
set -euo pipefail
ROOT=/work
log() { echo "$(date -u +%FT%TZ) vbpl-sync: $*"; }

exec 9>"$ROOT/.sync.lock"
flock -n 9 || { log "skip: previous run still going"; exit 0; }
touch "$ROOT/.sync.started"

BASE_PREFIX="${VBPL_S3_PREFIX:-werag/vbpl}"
BASE_PREFIX="${BASE_PREFIX%/}" # "vbpl/" must not turn "vbpl/-province-…" into a sub-prefix
# VBPL_PROVINCE_IDS: "28 30" hoặc "28,30" → (28 30)
read -r -a provinces <<<"${VBPL_PROVINCE_IDS//,/ }"
crawl_scope=()
import_scope=()
if [ "${#provinces[@]}" -gt 0 ]; then
	for id in "${provinces[@]}"; do
		[[ "$id" =~ ^[A-Za-z0-9_-]+$ ]] || { log "bad province id '$id' in VBPL_PROVINCE_IDS"; exit 2; }
		crawl_scope+=(--province "$id")
	done
	import_scope=(-merge -province-mode)
	scope="province-$(IFS=-; echo "${provinces[*]}")"
	WORK="$ROOT/$scope"
	PREFIX="$BASE_PREFIX-$scope"
	log "province mode: ${provinces[*]}"
else
	WORK="$ROOT"
	PREFIX="$BASE_PREFIX"
fi
mkdir -p "$WORK"

: "${VBPL_S3_ENDPOINT:?VBPL_S3_ENDPOINT is required}"
: "${VBPL_S3_BUCKET:?VBPL_S3_BUCKET is required}"
DEST="store/$VBPL_S3_BUCKET/$PREFIX"
mc alias set store "$VBPL_S3_ENDPOINT" "${VBPL_S3_ACCESS_KEY:?}" "${VBPL_S3_SECRET_KEY:?}" >/dev/null

if [ ! -f "$WORK/state.sqlite" ] && mc stat "$DEST/state.sqlite" >/dev/null 2>&1; then
	log "restore working copy from $DEST"
	mc mirror --quiet "$DEST" "$WORK"
fi

log "crawl into $WORK"
# shellcheck disable=SC2086 # VBPL_CRAWL_ARGS is a list of extra flags
python3 -I -u /app/crawl_vbpl.py "$WORK" "${crawl_scope[@]}" ${VBPL_CRAWL_ARGS:-}

log "import into $DB_HOST/$DB_NAME ${import_scope[*]}"
legal-catalog-import -documents "$WORK/documents.jsonl" -relations "$WORK/relations.jsonl" \
	-snapshot "$(date -u +%F)" "${import_scope[@]}"

# --remove also deletes the HTML of documents that turned fully expired;
# it needs delete rights, which append-only (backup) keys lack.
remove=()
[ "${VBPL_S3_REMOVE:-0}" = "1" ] && remove=(--remove)
log "push to $DEST"
# in central mode the province work dirs live under /work: never mirror them
mc mirror --quiet --overwrite "${remove[@]}" \
	--exclude ".sync.*" --exclude "*.tmp" --exclude "*.log" --exclude "province-*" \
	"$WORK" "$DEST"
touch "$ROOT/.sync.ok"
log "done"
