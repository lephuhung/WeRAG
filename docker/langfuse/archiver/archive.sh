#!/usr/bin/env bash
# Langfuse archiver: copies each UTC day of traces / observations / scores out
# of ClickHouse into Parquet files on S3-compatible storage (MinIO), so the
# data survives a ClickHouse retention cut and can be read by training jobs
# without going through Langfuse.
#
# Layout:  s3://<bucket>/<prefix><table>/dt=YYYY-MM-DD/<table>.parquet
#
# The s3() calls run inside the ClickHouse server, so the endpoint must be
# reachable from the langfuse-clickhouse container, not only from this one.
#
# Every run:
#   * re-exports the last LANGFUSE_ARCHIVE_LOOKBACK_DAYS days (Langfuse keeps
#     updating a trace after it starts, so a day is not final at midnight);
#   * exports any older day that has no file yet (first run = full backfill);
#   * when LANGFUSE_ARCHIVE_RETENTION_DAYS > 0, deletes days older than that
#     from ClickHouse — only after the archived row count matches;
#   * re-exports the days that held traces of a deleted account (below).
#
# Re-export requests (account deletion). The archive is kept forever, so a
# day file must not keep the traces WeRAG erased from Langfuse. Before the
# backend deletes traces it writes a marker object
#     s3://<bucket>/<prefix>_reexport/<name>.tsv   (one trace id per line)
# Each run takes the markers older than ARCHIVE_REEXPORT_MIN_AGE_MINUTES
# (Langfuse deletes in the background) that are not done yet, and for each:
#   1. waits (next run) while ClickHouse still has any of those trace ids
#      in traces / observations / scores;
#   2. finds, in the archive itself, every day file of each table that holds
#      one of the ids (scores can land days after their trace);
#   3. re-exports those days from ClickHouse — a day left with no row is
#      overwritten with an empty file (ClickHouse cannot delete S3 objects);
#   4. checks the ids are gone from those files and records the marker in
#      werag_archive.reexport_done (markers are not deleted here: the
#      bucket's lifecycle rule expires _reexport/, see setup-lifecycle.sh).
# Idempotent: a marker interrupted half-way is simply run again.
set -euo pipefail

CH_HOST=${CLICKHOUSE_HOST:-langfuse-clickhouse}
CH_PORT=${CLICKHOUSE_PORT:-9000}
CH_USER=${CLICKHOUSE_USER:-clickhouse}
CH_PASSWORD=${CLICKHOUSE_PASSWORD:-clickhouse}

S3_ENDPOINT=${ARCHIVE_S3_ENDPOINT:?ARCHIVE_S3_ENDPOINT is required}
S3_BUCKET=${ARCHIVE_S3_BUCKET:?ARCHIVE_S3_BUCKET is required}
S3_PREFIX=${ARCHIVE_S3_PREFIX:-archive/}
S3_ACCESS_KEY=${ARCHIVE_S3_ACCESS_KEY:?ARCHIVE_S3_ACCESS_KEY is required}
S3_SECRET_KEY=${ARCHIVE_S3_SECRET_KEY:?ARCHIVE_S3_SECRET_KEY is required}

RUN_HOUR=${ARCHIVE_HOUR_UTC:-2}
LOOKBACK_DAYS=${ARCHIVE_LOOKBACK_DAYS:-3}
RETENTION_DAYS=${ARCHIVE_RETENTION_DAYS:-0}
REEXPORT_MIN_AGE_MINUTES=${ARCHIVE_REEXPORT_MIN_AGE_MINUTES:-30}

# table -> column that decides which day a row belongs to
declare -A DAY_COLUMN=([traces]=timestamp [observations]=start_time [scores]=timestamp)
# table -> column holding the trace id
declare -A TRACE_COLUMN=([traces]=id [observations]=trace_id [scores]=trace_id)
TABLES=(traces observations scores)

log() { echo "[langfuse-archiver] $(date -u +%FT%TZ) $*"; }

# SQL string literal
q() { printf "'%s'" "${1//\'/\'\'}"; }

ch() {
	clickhouse-client --host "$CH_HOST" --port "$CH_PORT" \
		--user "$CH_USER" --password "$CH_PASSWORD" "$@"
}

s3_url() { # table day
	printf '%s/%s/%s%s/dt=%s/%s.parquet' "${S3_ENDPOINT%/}" "$S3_BUCKET" "$S3_PREFIX" "$1" "$2" "$1"
}

s3_fn() { # table day
	printf "s3(%s, %s, %s, 'Parquet')" "$(q "$(s3_url "$1" "$2")")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")"
}

source_rows() { # table day
	ch -q "SELECT count() FROM default.$1 FINAL WHERE is_deleted = 0 AND toDate(${DAY_COLUMN[$1]}) = $(q "$2")"
}

# Prints the archived row count, or nothing when the file does not exist.
archived_rows() { # table day
	ch -q "SELECT count() FROM $(s3_fn "$1" "$2")" 2>/dev/null || true
}

export_day() { # table day
	local rows
	rows=$(source_rows "$1" "$2")
	if [[ "$rows" == 0 ]]; then
		# nothing left that day: an archived file (rows since deleted)
		# becomes empty, as ClickHouse cannot delete the object
		if [[ -n "$(archived_rows "$1" "$2")" ]]; then
			ch --s3_truncate_on_insert=1 -q "
				INSERT INTO FUNCTION $(s3_fn "$1" "$2")
				SELECT * FROM default.$1 WHERE 0"
			log "emptied $1 $2 (no row left)"
		fi
		return
	fi
	ch --s3_truncate_on_insert=1 -q "
		INSERT INTO FUNCTION $(s3_fn "$1" "$2")
		SELECT * FROM default.$1 FINAL
		WHERE is_deleted = 0 AND toDate(${DAY_COLUMN[$1]}) = $(q "$2")"
	log "exported $1 $2 ($rows rows)"
}

purge_day() { # table day
	local want got
	want=$(source_rows "$1" "$2")
	got=$(archived_rows "$1" "$2")
	if [[ "$want" == 0 ]]; then
		return
	fi
	if [[ -z "$got" || "$got" -lt "$want" ]]; then
		log "keep $1 $2: archive has ${got:-no file} rows, ClickHouse has $want"
		return
	fi
	ch -q "DELETE FROM default.$1 WHERE toDate(${DAY_COLUMN[$1]}) = $(q "$2")"
	log "purged $1 $2 ($want rows, archived)"
}

reexport_glob() { # s3() over every marker
	printf "s3(%s, %s, %s, 'One')" \
		"$(q "${S3_ENDPOINT%/}/$S3_BUCKET/${S3_PREFIX}_reexport/*.tsv")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")"
}

marker_ids() { # marker path (bucket/key) -> SQL subquery of its trace ids
	printf "(SELECT id FROM s3(%s, %s, %s, 'TSV', 'id String') WHERE id != '')" \
		"$(q "${S3_ENDPOINT%/}/$1")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")"
}

# Prints the days whose archived file of the table holds one of the ids;
# fails (non-zero) when the archive cannot be read, so a marker is never
# taken as done on an error. Only the trace-id column is read.
archive_days_with() { # table ids-subquery
	local glob
	glob=$(printf "s3(%s, %s, %s, 'Parquet', %s)" \
		"$(q "${S3_ENDPOINT%/}/$S3_BUCKET/${S3_PREFIX}$1/dt=*/$1.parquet")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")" \
		"$(q "${TRACE_COLUMN[$1]} Nullable(String)")")
	ch --s3_throw_on_zero_files_match=0 -q "SELECT DISTINCT extract(_path, 'dt=([0-9]{4}-[0-9]{2}-[0-9]{2})/') d FROM $glob
		WHERE ${TRACE_COLUMN[$1]} IN $2 ORDER BY d"
}

process_reexports() {
	local marker ids table day left days waiting=0 done_n=0
	ch -q "CREATE DATABASE IF NOT EXISTS werag_archive"
	ch -q "CREATE TABLE IF NOT EXISTS werag_archive.reexport_done
		(path String, done_at DateTime DEFAULT now()) ENGINE = MergeTree ORDER BY path"
	local markers
	if ! markers=$(ch --s3_throw_on_zero_files_match=0 -q "SELECT _path FROM $(reexport_glob)
		WHERE _time < now() - INTERVAL $REEXPORT_MIN_AGE_MINUTES MINUTE
		  AND _path NOT IN (SELECT path FROM werag_archive.reexport_done)
		ORDER BY _time"); then
		log "re-export requests not listed"
		return 1
	fi
	for marker in $markers; do
		ids=$(marker_ids "$marker")
		# 1. Langfuse must have finished deleting
		left=0
		local n
		for table in "${TABLES[@]}"; do
			if ! n=$(ch -q "SELECT count() FROM default.$table FINAL
				WHERE is_deleted = 0 AND ${TRACE_COLUMN[$table]} IN $ids"); then
				n=1 # unreadable marker or table: try again next run
			fi
			left=$((left + n))
		done
		if (( left > 0 )); then
			log "re-export $marker waits: ClickHouse still has $left rows of its traces"
			waiting=$((waiting + 1))
			continue
		fi
		# 2.-3. every archived day holding one of the ids, from ClickHouse again
		local ok=1
		for table in "${TABLES[@]}"; do
			if ! days=$(archive_days_with "$table" "$ids"); then
				log "re-export $marker: $table archive not readable"
				ok=0
				continue
			fi
			for day in $days; do
				export_day "$table" "$day" || { log "re-export $table $day failed"; ok=0; }
			done
			# 4. the ids are gone from the archive
			if ! days=$(archive_days_with "$table" "$ids") || [[ -n "$days" ]]; then
				log "re-export $marker: $table still holds its traces (${days:-unreadable})"
				ok=0
			fi
		done
		if (( ok )); then
			ch -q "INSERT INTO werag_archive.reexport_done (path) VALUES ($(q "$marker"))"
			log "re-export $marker done"
			done_n=$((done_n + 1))
		fi
	done
	if [[ -n "$markers" ]]; then
		log "re-export requests: $done_n done, $waiting waiting"
	fi
}

run_once() {
	local today recent_from purge_before table day
	today=$(date -u +%F)
	recent_from=$(date -u -d "-${LOOKBACK_DAYS} days" +%F)
	for table in "${TABLES[@]}"; do
		for day in $(ch -q "SELECT DISTINCT toString(toDate(${DAY_COLUMN[$table]})) d FROM default.$table WHERE toDate(${DAY_COLUMN[$table]}) < today() ORDER BY d"); do
			if [[ "$day" > "$recent_from" || "$day" == "$recent_from" || -z "$(archived_rows "$table" "$day")" ]]; then
				export_day "$table" "$day" || log "export $table $day failed"
			fi
		done
	done
	if (( RETENTION_DAYS > 0 )); then
		purge_before=$(date -u -d "-${RETENTION_DAYS} days" +%F)
		for table in "${TABLES[@]}"; do
			for day in $(ch -q "SELECT DISTINCT toString(toDate(${DAY_COLUMN[$table]})) d FROM default.$table WHERE toDate(${DAY_COLUMN[$table]}) < $(q "$purge_before") ORDER BY d"); do
				purge_day "$table" "$day" || log "purge $table $day failed"
			done
		done
	fi
	process_reexports || log "re-export requests failed"
	log "run finished (today=$today, re-export from $recent_from, retention=${RETENTION_DAYS}d)"
}

seconds_until_next_run() {
	local now next
	now=$(date -u +%s)
	next=$(date -u -d "today ${RUN_HOUR}:00" +%s)
	if (( next <= now )); then
		next=$(date -u -d "tomorrow ${RUN_HOUR}:00" +%s)
	fi
	echo $(( next - now ))
}

case "${1:-loop}" in
once)
	run_once
	;;
reexport)
	process_reexports
	;;
loop)
	log "target $(s3_url '<table>' 'YYYY-MM-DD'), daily at ${RUN_HOUR}:00 UTC"
	run_once || log "initial run failed"
	while true; do
		sleep "$(seconds_until_next_run)"
		run_once || log "run failed"
	done
	;;
*)
	echo "usage: $0 [loop|once|reexport]" >&2
	exit 2
	;;
esac
