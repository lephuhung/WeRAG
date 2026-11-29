#!/usr/bin/env bash
# Lifecycle rules of the Langfuse MinIO bucket (idempotent: the bucket's
# whole lifecycle configuration is replaced by the rules below, so running
# it again changes nothing).
#
#   events/otel/        expires after OTEL_EXPIRE_DAYS (default 30). The raw
#                       OTLP request bodies Langfuse buffers before ingestion.
#                       Only the otel-ingestion job reads them (worker
#                       queues/otelIngestionQueue.js, 6 attempts with a 5 s
#                       exponential backoff, i.e. done within minutes); trace
#                       deletion does not remove them (not in
#                       blob_storage_file_log), so without this rule they keep
#                       the content of erased traces forever.
#   archive/_reexport/  expires after REEXPORT_EXPIRE_DAYS (default 90): the
#                       archiver's re-export requests (archive.sh), done ones
#                       are recorded in ClickHouse.
# The Parquet archive itself (archive/<table>/) has no rule: kept forever.
#
# Usage (on the docker host; runs mc inside the MinIO container with its
# root credentials):
#   bash docker/langfuse/setup-lifecycle.sh            # apply
#   bash docker/langfuse/setup-lifecycle.sh --dry-run  # print the rules only
# Environment: MINIO_CONTAINER (WeKnora-langfuse-minio), BUCKET (langfuse),
# EVENTS_PREFIX (events/), ARCHIVE_PREFIX (archive/), DOCKER (docker).
set -euo pipefail

MINIO_CONTAINER=${MINIO_CONTAINER:-WeKnora-langfuse-minio}
BUCKET=${BUCKET:-langfuse}
EVENTS_PREFIX=${EVENTS_PREFIX:-events/}
ARCHIVE_PREFIX=${ARCHIVE_PREFIX:-archive/}
OTEL_EXPIRE_DAYS=${OTEL_EXPIRE_DAYS:-30}
REEXPORT_EXPIRE_DAYS=${REEXPORT_EXPIRE_DAYS:-90}
DOCKER=${DOCKER:-docker}

rules() {
	cat <<JSON
{
  "Rules": [
    {
      "ID": "werag-expire-otel-events",
      "Status": "Enabled",
      "Filter": {"Prefix": "${EVENTS_PREFIX}otel/"},
      "Expiration": {"Days": ${OTEL_EXPIRE_DAYS}}
    },
    {
      "ID": "werag-expire-archive-reexport-requests",
      "Status": "Enabled",
      "Filter": {"Prefix": "${ARCHIVE_PREFIX}_reexport/"},
      "Expiration": {"Days": ${REEXPORT_EXPIRE_DAYS}}
    }
  ]
}
JSON
}

if [[ "${1:-}" == "--dry-run" ]]; then
	rules
	exit 0
fi

rules | $DOCKER exec -i "$MINIO_CONTAINER" sh -c '
	set -e
	export MC_CONFIG_DIR=/tmp/.mc-lifecycle
	mc alias set werag-lifecycle http://localhost:9000 "$MINIO_ROOT_USER" "$MINIO_ROOT_PASSWORD" >/dev/null
	mc ilm import "werag-lifecycle/'"$BUCKET"'"
	mc ilm rule ls "werag-lifecycle/'"$BUCKET"'"
	rm -rf "$MC_CONFIG_DIR"
'
