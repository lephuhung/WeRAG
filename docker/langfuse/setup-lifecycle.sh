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
#   bash docker/langfuse/setup-lifecycle.sh --force    # apply even when the
#                                                      # bucket has rules of
#                                                      # its own (they go)
# The current rules are printed first. When the bucket has a rule whose ID
# is not one of ours, nothing is changed without --force (the import
# replaces the whole configuration).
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

OUR_IDS="werag-expire-otel-events werag-expire-archive-reexport-requests"

case "${1:-}" in
--dry-run)
	rules
	exit 0
	;;
--force | "") ;;
*)
	echo "usage: $0 [--dry-run|--force]" >&2
	exit 2
	;;
esac
FORCE=0
[[ "${1:-}" == "--force" ]] && FORCE=1

# mc inside the MinIO container; $1 = shell commands (alias "l" is set)
in_minio() {
	$DOCKER exec -i "$MINIO_CONTAINER" sh -c '
		set -e
		export MC_CONFIG_DIR=/tmp/.mc-lifecycle
		trap "rm -rf $MC_CONFIG_DIR" EXIT
		mc alias set l http://localhost:9000 "$MINIO_ROOT_USER" "$MINIO_ROOT_PASSWORD" >/dev/null
		'"$1"
}

# rule_ids: the IDs in a lifecycle JSON document (stdin), one per line;
# whitespace and indentation around ":" are accepted (no JSON tool in the
# MinIO image).
rule_ids() {
	grep -oE '"ID"[[:space:]]*:[[:space:]]*"[^"]*"' | sed -E 's/^"ID"[[:space:]]*:[[:space:]]*"//; s/"$//'
}

# The current configuration. "mc ilm rule ls --json" answers
# NoSuchLifecycleConfiguration when the bucket has none; any other failure
# (bucket missing, credentials, MinIO down) stops the script.
listing=$(in_minio 'out=$(mc ilm rule ls --json "l/'"$BUCKET"'" 2>&1) && rc=0 || rc=$?
	printf "%s\n__rc=%s\n" "$out" "$rc"') || {
	echo "Cannot reach MinIO in $MINIO_CONTAINER; nothing changed." >&2
	exit 1
}
rc=$(printf '%s\n' "$listing" | sed -n 's/^__rc=//p' | tail -1)
current=$(printf '%s\n' "$listing" | grep -v '^__rc=' || true)
if [[ "$rc" != 0 ]]; then
	if printf '%s' "$current" | grep -q 'NoSuchLifecycleConfiguration'; then
		current=""
	else
		echo "Cannot read the lifecycle rules of $BUCKET; nothing changed:" >&2
		printf '%s\n' "$current" >&2
		exit 1
	fi
fi
echo "Current lifecycle rules of $BUCKET:"
if [[ -n "$current" ]]; then
	printf '%s\n' "$current"
else
	echo "  (none)"
fi
unknown=""
while IFS= read -r id; do
	[[ -n "$id" ]] || continue
	case " $OUR_IDS " in
	*" $id "*) ;;
	*) unknown="$unknown $id" ;;
	esac
done < <(printf '%s' "$current" | rule_ids)
if [[ -n "$unknown" && $FORCE == 0 ]]; then
	echo "The bucket has rules that are not ours:$unknown" >&2
	echo "Nothing changed. Re-run with --force to replace them (merge them into rules() first to keep them)." >&2
	exit 1
fi

rules | in_minio "mc ilm import l/$BUCKET && mc ilm rule ls l/$BUCKET"
