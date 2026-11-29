#!/usr/bin/env bash
# End-to-end test of archive.sh's re-export requests against THROWAWAY
# containers (a private docker network, a fresh MinIO and ClickHouse with a
# minimal Langfuse-like schema). Never point it at the live stack.
#
#   bash docker/langfuse/archiver/test-reexport.sh
#
# Needs docker and the images minio/minio and clickhouse/clickhouse-server:24.8.
set -euo pipefail

HERE=$(cd "$(dirname "$0")" && pwd)
SUFFIX=$$
NET=archtest-net-$SUFFIX
MINIO=archtest-minio-$SUFFIX
CH=archtest-ch-$SUFFIX
DOCKER=${DOCKER:-docker}
MINIO_IMAGE=${MINIO_IMAGE:-minio/minio:RELEASE.2025-09-07T16-13-09Z}
CH_IMAGE=${CH_IMAGE:-clickhouse/clickhouse-server:24.8}

cleanup() {
	$DOCKER rm -f "$MINIO" "$CH" >/dev/null 2>&1 || true
	$DOCKER network rm "$NET" >/dev/null 2>&1 || true
}
trap cleanup EXIT

$DOCKER network create "$NET" >/dev/null
$DOCKER run -d --name "$MINIO" --network "$NET" \
	-e MINIO_ROOT_USER=testkey -e MINIO_ROOT_PASSWORD=testsecret123 \
	--entrypoint sh "$MINIO_IMAGE" -c 'mkdir -p /data/langfuse && minio server /data' >/dev/null
$DOCKER run -d --name "$CH" --network "$NET" \
	-e CLICKHOUSE_USER=clickhouse -e CLICKHOUSE_PASSWORD=clickhouse -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
	-v "$HERE/archive.sh:/archive.sh:ro" "$CH_IMAGE" >/dev/null

ch() { $DOCKER exec -i "$CH" clickhouse-client --user clickhouse --password clickhouse "$@"; }
for _ in $(seq 60); do ch -q "SELECT 1" >/dev/null 2>&1 && break; sleep 1; done

archiver() { # mode
	$DOCKER exec -e CLICKHOUSE_HOST=localhost -e CLICKHOUSE_USER=clickhouse -e CLICKHOUSE_PASSWORD=clickhouse \
		-e ARCHIVE_S3_ENDPOINT="http://$MINIO:9000" -e ARCHIVE_S3_BUCKET=langfuse -e ARCHIVE_S3_PREFIX=archive/ \
		-e ARCHIVE_S3_ACCESS_KEY=testkey -e ARCHIVE_S3_SECRET_KEY=testsecret123 \
		-e ARCHIVE_LOOKBACK_DAYS=3 -e ARCHIVE_RETENTION_DAYS=0 -e ARCHIVE_REEXPORT_MIN_AGE_MINUTES=0 \
		"$CH" bash /archive.sh "$1"
}

S3="'http://$MINIO:9000/langfuse"
KEYS="'testkey', 'testsecret123'"
archived() { # table day -> rows in the archived file ("missing" when there is none)
	ch -q "SELECT count() FROM s3($S3/archive/$1/dt=$2/$1.parquet', $KEYS, 'Parquet')" 2>/dev/null || echo missing
}
fail() { echo "FAIL: $*" >&2; exit 1; }
expect() { # what got want
	[[ "$2" == "$3" ]] || fail "$1: got '$2', want '$3'"
	echo "ok   $1 = $3"
}

D1=$(date -u -d '-5 days' +%F) # t1 + t2 + their observations
D2=$(date -u -d '-6 days' +%F) # t3 only
D0=$(date -u -d '-4 days' +%F) # a later score of t1

for table in traces observations scores; do
	case $table in
	traces) cols="id String, timestamp DateTime64(3)" ;;
	observations) cols="id String, trace_id String, start_time DateTime64(3)" ;;
	scores) cols="id String, trace_id Nullable(String), timestamp DateTime64(3), comment String" ;;
	esac
	ch -q "CREATE TABLE default.$table ($cols, project_id String DEFAULT 'p', event_ts DateTime64(3) DEFAULT now(),
		is_deleted UInt8 DEFAULT 0) ENGINE = ReplacingMergeTree(event_ts, is_deleted) ORDER BY id"
done
ch -q "INSERT INTO default.traces (id, timestamp) VALUES ('t1', '$D1 10:00:00'), ('t2', '$D1 11:00:00'), ('t3', '$D2 12:00:00')"
ch -q "INSERT INTO default.observations (id, trace_id, start_time) VALUES ('o1', 't1', '$D1 10:00:01'), ('o2', 't2', '$D1 11:00:01'), ('o3', 't3', '$D2 12:00:01')"
ch -q "INSERT INTO default.scores (id, trace_id, timestamp, comment) VALUES ('s1', 't1', '$D0 09:00:00', 'sai luật')"

echo "--- daily run: first archive"
archiver once
expect "traces $D1" "$(archived traces "$D1")" 2
expect "traces $D2" "$(archived traces "$D2")" 1
expect "observations $D1" "$(archived observations "$D1")" 2
expect "scores $D0" "$(archived scores "$D0")" 1

echo "--- a marker while Langfuse still has the traces: it waits"
ch -q "INSERT INTO FUNCTION s3($S3/archive/_reexport/req-1.tsv', $KEYS, 'TSV', 'id String') VALUES ('t1'), ('t3')"
archiver reexport
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 0
expect "traces $D1 untouched" "$(archived traces "$D1")" 2

echo "--- Langfuse deletes t1 and t3, the marker is processed"
for table in traces observations scores; do
	col=id
	[[ $table != traces ]] && col=trace_id
	ch -q "DELETE FROM default.$table WHERE $col IN ('t1', 't3')"
done
archiver reexport
expect "traces $D1" "$(archived traces "$D1")" 1
expect "traces $D1 keeps t2" "$(ch -q "SELECT id FROM s3($S3/archive/traces/dt=$D1/traces.parquet', $KEYS, 'Parquet')")" t2
expect "traces $D2 emptied" "$(archived traces "$D2")" 0
expect "observations $D1" "$(archived observations "$D1")" 1
expect "observations $D2 emptied" "$(archived observations "$D2")" 0
expect "scores $D0 (a later day) emptied" "$(archived scores "$D0")" 0
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 1

echo "--- idempotent: a second run does nothing, the daily run still works"
archiver reexport
archiver once
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 1
expect "traces $D1" "$(archived traces "$D1")" 1
expect "traces $D2 still empty" "$(archived traces "$D2")" 0

echo "PASS"
