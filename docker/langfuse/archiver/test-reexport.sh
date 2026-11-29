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

ch() { $DOCKER exec "$CH" clickhouse-client --user clickhouse --password clickhouse "$@" </dev/null; }
for _ in $(seq 60); do ch -q "SELECT 1" >/dev/null 2>&1 && break; sleep 1; done

archiver() { # mode [extra docker exec args]
	local mode=$1
	shift
	$DOCKER exec "$@" -e CLICKHOUSE_HOST=localhost -e CLICKHOUSE_USER=clickhouse -e CLICKHOUSE_PASSWORD=clickhouse \
		-e ARCHIVE_S3_ENDPOINT="http://$MINIO:9000" -e ARCHIVE_S3_BUCKET=langfuse -e ARCHIVE_S3_PREFIX=archive/ \
		-e ARCHIVE_S3_ACCESS_KEY=testkey -e ARCHIVE_S3_SECRET_KEY=testsecret123 \
		-e ARCHIVE_LOOKBACK_DAYS=3 -e ARCHIVE_RETENTION_DAYS=0 -e ARCHIVE_REEXPORT_MIN_AGE_MINUTES=0 \
		"$CH" bash /archive.sh "$mode"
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
D0=$(date -u -d '-4 days' +%F) # a later score of t1, a session score (no trace)
D3=$(date -u -d '-7 days' +%F) # t4 (erased) + t5 (another user); later purged from ClickHouse

for table in traces observations scores; do
	case $table in
	traces) cols="id String, timestamp DateTime64(3), tags Array(String),
		metadata Map(LowCardinality(String), String), total_cost Decimal64(12), end_time Nullable(DateTime64(3))" ;;
	observations) cols="id String, trace_id String, start_time DateTime64(3)" ;;
	scores) cols="id String, trace_id Nullable(String), timestamp DateTime64(3), comment String" ;;
	esac
	ch -q "CREATE TABLE default.$table ($cols, project_id String DEFAULT 'p', event_ts DateTime64(3) DEFAULT now(),
		is_deleted UInt8 DEFAULT 0) ENGINE = ReplacingMergeTree(event_ts, is_deleted) ORDER BY id"
done
ch -q "INSERT INTO default.traces (id, timestamp, tags, metadata, total_cost, end_time) VALUES
	('t1', '$D1 10:00:00', ['a'], {'k': 'v1'}, 0.000000000001, NULL),
	('t2', '$D1 11:00:00', ['chat', 'legal'], {'model': 'qwen', 'lang': 'vi'}, 12.345678901234, '$D1 11:00:05.123'),
	('t3', '$D2 12:00:00', [], {}, 0, NULL),
	('t4', '$D3 08:00:00', ['x'], {'k': 'v4'}, 1, '$D3 08:00:01'),
	('t5', '$D3 09:00:00', ['y', 'z'], {'model': 'deepseek'}, 0.5, NULL)"
ch -q "INSERT INTO default.observations (id, trace_id, start_time) VALUES ('o1', 't1', '$D1 10:00:01'), ('o2', 't2', '$D1 11:00:01'), ('o3', 't3', '$D2 12:00:01')"
ch -q "INSERT INTO default.scores (id, trace_id, timestamp, comment) VALUES ('s1', 't1', '$D0 09:00:00', 'sai luật'),
	('s2', NULL, '$D0 10:00:00', 'phiên')"

echo "--- daily run: first archive"
archiver once
expect "traces $D1" "$(archived traces "$D1")" 2
expect "traces $D2" "$(archived traces "$D2")" 1
expect "observations $D1" "$(archived observations "$D1")" 2
expect "scores $D0" "$(archived scores "$D0")" 2
expect "traces $D3" "$(archived traces "$D3")" 2
# content of the rows that must survive, per file (a hash over every column)
kept_hash() { # table day [where]
	ch --schema_inference_make_columns_nullable=auto -q "SELECT count(), groupBitXor(sipHash64(toString(tuple(*))))
		FROM s3($S3/archive/$1/dt=$2/$1.parquet', $KEYS, 'Parquet') ${3:-}"
}
hash_traces_d1=$(kept_hash traces "$D1" "WHERE id NOT IN ('t1', 't3', 't4')")
hash_traces_d3=$(kept_hash traces "$D3" "WHERE id NOT IN ('t1', 't3', 't4')")
hash_scores_d0=$(kept_hash scores "$D0" "WHERE ifNull(trace_id, '') NOT IN ('t1', 't3', 't4')")
hash_obs_d1=$(kept_hash observations "$D1" "WHERE trace_id NOT IN ('t1', 't3', 't4')")
schema_before=$(ch --schema_inference_make_columns_nullable=auto -q "DESCRIBE s3($S3/archive/traces/dt=$D1/traces.parquet', $KEYS, 'Parquet')")
scores_schema_before=$(ch --schema_inference_make_columns_nullable=auto -q "DESCRIBE s3($S3/archive/scores/dt=$D0/scores.parquet', $KEYS, 'Parquet')")
case "$scores_schema_before" in *"trace_id	Nullable(String)"*) ;; *) fail "scores.trace_id must read as Nullable: $scores_schema_before" ;; esac
case "$schema_before" in *"id	String"*) ;; *) fail "traces.id must read as non-null String: $schema_before" ;; esac

echo "--- ClickHouse loses $D3 entirely (retention purge, reset): the archive is the only copy"
ch -q "DELETE FROM default.traces WHERE toDate(timestamp) = '$D3'"

echo "--- a marker while Langfuse still has the traces: it waits"
ch -q "INSERT INTO FUNCTION s3($S3/archive/_reexport/req-1.tsv', $KEYS, 'TSV', 'id String') VALUES ('t1'), ('t3'), ('t4')"
sleep 1
out=$(archiver reexport 2>&1)
echo "$out"
case "$out" in *"waits: ClickHouse still has"*) ;; *) fail "the marker did not wait" ;; esac
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 0
expect "traces $D1 untouched" "$(archived traces "$D1")" 2

echo "--- Langfuse deletes t1 and t3, the marker is processed"
for table in traces observations scores; do
	col=id
	[[ $table != traces ]] && col=trace_id
	ch -q "DELETE FROM default.$table WHERE $col IN ('t1', 't3', 't4')"
done
echo "--- a copy that loses rows is undone: the day file is restored, the marker stays pending"
out=$(archiver reexport -e ARCHIVE_TEST_BREAK_COPY=1 2>&1) || true
echo "$out"
case "$out" in *"original restored"*) ;; *) fail "no restore after a broken copy" ;; esac
expect "traces $D1 restored" "$(archived traces "$D1")" 2
expect "traces $D3 restored" "$(archived traces "$D3")" 2
expect "done markers after a broken copy" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 0

echo "--- a temporary copy that cannot be emptied keeps the marker pending"
out=$(archiver reexport -e ARCHIVE_TEST_BREAK_EMPTY=1 2>&1) || true
echo "$out"
expect "traces $D1 rewritten" "$(archived traces "$D1")" 1
expect "done markers while a copy holds the erased rows" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 0
expect "the original copy still holds erased rows" "$(ch -q "SELECT count() > 0 FROM s3($S3/archive/_reexport/tmp/traces-*.parquet', $KEYS, 'Parquet', 'id Nullable(String)') WHERE id IN ('t1', 't3', 't4')")" 1
case "$out" in *"temporary copies of traces still hold its traces"*) ;; *) fail "the final scan missed the temporary copies" ;; esac

echo "--- the next run succeeds (scrubs the copies)"
archiver reexport
expect "traces $D1" "$(archived traces "$D1")" 1
expect "traces $D1 keeps t2" "$(ch -q "SELECT id FROM s3($S3/archive/traces/dt=$D1/traces.parquet', $KEYS, 'Parquet')")" t2
expect "traces $D2 emptied" "$(archived traces "$D2")" 0
expect "observations $D1" "$(archived observations "$D1")" 1
expect "observations $D2 emptied" "$(archived observations "$D2")" 0
expect "scores schema unchanged" "$(ch --schema_inference_make_columns_nullable=auto -q "DESCRIBE s3($S3/archive/scores/dt=$D0/scores.parquet', $KEYS, 'Parquet')")" "$scores_schema_before"
expect "scores $D0: t1's later score gone, the session score kept" "$(ch -q "SELECT id FROM s3($S3/archive/scores/dt=$D0/scores.parquet', $KEYS, 'Parquet')")" s2
expect "the session score keeps its NULL trace id" "$(ch --schema_inference_make_columns_nullable=auto -q "SELECT isNull(trace_id) FROM s3($S3/archive/scores/dt=$D0/scores.parquet', $KEYS, 'Parquet')")" 1
expect "traces $D3 (not in ClickHouse): other user's row kept" "$(ch -q "SELECT id FROM s3($S3/archive/traces/dt=$D3/traces.parquet', $KEYS, 'Parquet')")" t5
expect "traces $D1 schema unchanged" "$(ch --schema_inference_make_columns_nullable=auto -q "DESCRIBE s3($S3/archive/traces/dt=$D1/traces.parquet', $KEYS, 'Parquet')")" "$schema_before"
expect "kept rows of traces $D1 unchanged" "$(kept_hash traces "$D1")" "$hash_traces_d1"
expect "kept rows of traces $D3 unchanged" "$(kept_hash traces "$D3")" "$hash_traces_d3"
expect "kept rows of scores $D0 unchanged" "$(kept_hash scores "$D0")" "$hash_scores_d0"
expect "kept rows of observations $D1 unchanged" "$(kept_hash observations "$D1")" "$hash_obs_d1"
expect "temporary copies emptied" "$(ch -q "SELECT sum(c) FROM (SELECT count() c FROM s3($S3/archive/_reexport/tmp/*.parquet', $KEYS, 'Parquet', 'id Nullable(String)'))")" 0
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 1

echo "--- idempotent: a second run does nothing, the daily run still works"
archiver reexport
archiver once
expect "done markers" "$(ch -q "SELECT count() FROM werag_archive.reexport_done")" 1
expect "traces $D1" "$(archived traces "$D1")" 1
expect "traces $D2 still empty" "$(archived traces "$D2")" 0
expect "traces $D3 still keeps t5" "$(archived traces "$D3")" 1

echo "--- a second re-export while one runs: it waits for the lock (here: gives up)"
$DOCKER exec -d "$CH" flock /tmp/langfuse-archiver-reexport.lock sleep 20
sleep 1
if out=$(archiver reexport -e ARCHIVE_REEXPORT_LOCK_WAIT=1 2>&1); then
	fail "re-export ran although the lock was held: $out"
fi
case "$out" in *"another run holds"*) echo "ok   locked out" ;; *) fail "unexpected: $out" ;; esac

echo "PASS"

