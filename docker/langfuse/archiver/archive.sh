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
#   * rewrites the day files that held traces of a deleted account (below).
#
# Re-export requests (account deletion). The archive is kept forever, so a
# day file must not keep the traces WeRAG erased from Langfuse. Before the
# backend deletes traces it writes a marker object
#     s3://<bucket>/<prefix>_reexport/<name>.tsv   (one trace id per line)
# Each run takes the markers older than ARCHIVE_REEXPORT_MIN_AGE_MINUTES
# (Langfuse deletes in the background) that are not done yet, and for each:
#   1. waits (next run) while ClickHouse still has any of those trace ids
#      in traces / observations / scores (so the daily re-export of recent
#      days cannot bring them back);
#   2. finds, in the archive itself, every day file of each table that holds
#      one of the ids (scores can land days after their trace);
#   3. rewrites each such file FROM ITSELF without those ids — never from
#      ClickHouse, which may no longer hold that day (purge, reset), so the
#      other rows of the only copy are kept: the filtered rows go to a
#      temporary object, its row count is checked, then it is copied over
#      the day file (an S3 PUT replaces an object atomically) and checked
#      again; a day left with no row becomes an empty file (ClickHouse
#      cannot delete S3 objects);
#   4. records the marker in werag_archive.reexport_done (markers are not
#      deleted here: the bucket's lifecycle rule expires _reexport/, see
#      docker/langfuse/setup-lifecycle.sh).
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
q() {
	local s=${1//\\/\\\\}
	printf "'%s'" "${s//\'/\'\'}"
}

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

s3_key_fn() { # bucket key -> s3() of that object
	printf "s3(%s, %s, %s, 'Parquet')" "$(q "${S3_ENDPOINT%/}/$S3_BUCKET/$1")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")"
}

# rewrite_without table day ids-subquery: the archived day file without the
# rows of those trace ids, rewritten from the file itself. A copy of the
# original is taken first; if the rewritten file does not have the expected
# row count it is put back (and checked), so a failed rewrite never loses
# rows. Both temporary objects are emptied at the end; if the restore
# itself fails the copy of the original is left in place (logged).
rewrite_without() {
	local table=$1 day=$2 ids=$3 file tmp bak keep n_old n_del n_tmp n_new n_bak col
	local nullable="--schema_inference_make_columns_nullable=auto" # the file's own column types
	col="ifNull(toString(${TRACE_COLUMN[$table]}), '')"            # NULL trace ids are kept
	file="${S3_PREFIX}$table/dt=$day/$table.parquet"
	tmp="${S3_PREFIX}_reexport/tmp/$table-$day.parquet"
	bak="${S3_PREFIX}_reexport/tmp/$table-$day.orig.parquet"
	keep="NOT ($col IN $ids)"
	n_old=$(ch -q "SELECT count() FROM $(s3_key_fn "$file")") || return 1
	n_del=$(ch -q "SELECT count() FROM $(s3_key_fn "$file") WHERE $col IN $ids") || return 1
	if [[ "$n_del" == 0 ]]; then
		return 0
	fi
	empty_tmp() { empty_object "$1" "$file"; }
	# the original, for a restore
	ch --s3_truncate_on_insert=1 $nullable -q "INSERT INTO FUNCTION $(s3_key_fn "$bak")
		SELECT * FROM $(s3_key_fn "$file")" || return 1
	n_bak=$(ch -q "SELECT count() FROM $(s3_key_fn "$bak")") || return 1
	if [[ "$n_bak" != "$n_old" ]]; then
		log "rewrite $table $day: copy of the original has $n_bak rows, want $n_old; day file kept"
		empty_tmp "$bak"
		return 1
	fi
	ch --s3_truncate_on_insert=1 $nullable -q "INSERT INTO FUNCTION $(s3_key_fn "$tmp")
		SELECT * FROM $(s3_key_fn "$file") WHERE $keep" || { empty_tmp "$bak"; return 1; }
	n_tmp=$(ch -q "SELECT count() FROM $(s3_key_fn "$tmp")") || { empty_tmp "$bak"; return 1; }
	if [[ "$n_tmp" != $((n_old - n_del)) ]]; then
		log "rewrite $table $day: filtered copy has $n_tmp rows, want $((n_old - n_del)); day file kept"
		empty_tmp "$tmp"
		empty_tmp "$bak"
		return 1
	fi
	n_new=""
	# ARCHIVE_TEST_BREAK_COPY (test-reexport.sh only) makes the copy lose
	# its rows, to exercise the restore
	local broken=""
	[[ -n "${ARCHIVE_TEST_BREAK_COPY:-}" ]] && broken="WHERE 0"
	if ch --s3_truncate_on_insert=1 $nullable -q "INSERT INTO FUNCTION $(s3_key_fn "$file")
		SELECT * FROM $(s3_key_fn "$tmp") $broken"; then
		n_new=$(ch -q "SELECT count() FROM $(s3_key_fn "$file")") || n_new=""
	fi
	if [[ "$n_new" != "$n_tmp" ]]; then
		log "rewrite $table $day: day file has ${n_new:-unreadable} rows after the copy, want $n_tmp; restoring the original"
		if ch --s3_truncate_on_insert=1 $nullable -q "INSERT INTO FUNCTION $(s3_key_fn "$file")
			SELECT * FROM $(s3_key_fn "$bak")" &&
			[[ "$(ch -q "SELECT count() FROM $(s3_key_fn "$file")")" == "$n_old" ]]; then
			log "rewrite $table $day: original restored ($n_old rows)"
			empty_tmp "$bak"
		else
			log "rewrite $table $day: RESTORE FAILED, the original is kept at $bak"
		fi
		empty_tmp "$tmp"
		return 1
	fi
	# the copies hold the kept rows and the original (erased rows included):
	# a copy left behind fails the day, so the marker stays pending and the
	# next run scrubs it (scrub_tmp)
	empty_tmp "$tmp" || return 1
	empty_tmp "$bak" || return 1
	log "rewrote $table $day without $n_del rows of erased traces ($n_new rows kept)"
}

# empty_object key schema-key: overwrites the object with an empty Parquet
# file of schema-key's columns, then checks it is empty. Fails (logged) when
# it cannot.
empty_object() {
	local nullable="--schema_inference_make_columns_nullable=auto" broken="" n
	# ARCHIVE_TEST_BREAK_EMPTY (test-reexport.sh only) makes this fail
	if [[ -n "${ARCHIVE_TEST_BREAK_EMPTY:-}" ]]; then
		log "temporary $1 not emptied (test switch)"
		return 1
	fi
	if ! ch --s3_truncate_on_insert=1 $nullable -q "INSERT INTO FUNCTION $(s3_key_fn "$1")
		SELECT * FROM $(s3_key_fn "$2") WHERE 0"; then
		log "temporary $1 not emptied"
		return 1
	fi
	n=$(ch -q "SELECT count() FROM $(s3_key_fn "$1")") || n=""
	if [[ "$n" != 0 ]]; then
		log "temporary $1 still has ${n:-unreadable} rows"
		return 1
	fi
}

# tmp_with table [ids-subquery]: the temporary objects of the table that
# hold one of the ids, or any row at all without ids (keys relative to the
# bucket); fails when unreadable.
tmp_with() {
	local glob
	glob=$(printf "s3(%s, %s, %s, 'Parquet', %s)" \
		"$(q "${S3_ENDPOINT%/}/$S3_BUCKET/${S3_PREFIX}_reexport/tmp/$1-*.parquet")" "$(q "$S3_ACCESS_KEY")" "$(q "$S3_SECRET_KEY")" \
		"$(q "${TRACE_COLUMN[$1]} Nullable(String)")")
	local where=""
	[[ -n "${2:-}" ]] && where="WHERE ${TRACE_COLUMN[$1]} IN $2"
	ch --s3_throw_on_zero_files_match=0 -q "SELECT DISTINCT substring(_path, position(_path, '/') + 1) k FROM $glob
		$where ORDER BY k"
}

# scrub_tmp table: empties every temporary object of the table that still
# has rows (copies an earlier run could not empty; the re-export lock is
# held, so no rewrite is using them).
scrub_tmp() {
	local listing key ok=0
	local -a keys
	listing=$(tmp_with "$1") || return 1
	mapfile -t keys <<<"$listing"
	for key in "${keys[@]}"; do
		[[ -n "$key" ]] || continue
		if empty_object "$key" "$key"; then
			log "scrubbed $key"
		else
			ok=1
		fi
	done
	return "$ok"
}

# The re-export phase holds an exclusive lock, so a manual "reexport" and
# the daily loop never rewrite the same files at once (the second waits).
REEXPORT_LOCK=${ARCHIVE_REEXPORT_LOCK:-/tmp/langfuse-archiver-reexport.lock}
REEXPORT_LOCK_WAIT=${ARCHIVE_REEXPORT_LOCK_WAIT:-3600}

process_reexports() {
	local rc=0
	exec 9>"$REEXPORT_LOCK"
	if ! flock -w "$REEXPORT_LOCK_WAIT" 9; then
		log "re-export requests skipped: another run holds $REEXPORT_LOCK"
		exec 9>&-
		return 1
	fi
	process_reexports_locked || rc=$?
	exec 9>&-
	return "$rc"
}

process_reexports_locked() {
	local marker ids table day left n ok waiting=0 done_n=0
	local -a markers days
	ch -q "CREATE DATABASE IF NOT EXISTS werag_archive"
	ch -q "CREATE TABLE IF NOT EXISTS werag_archive.reexport_done
		(path String, done_at DateTime DEFAULT now()) ENGINE = MergeTree ORDER BY path"
	local listing
	if ! listing=$(ch --s3_throw_on_zero_files_match=0 -q "SELECT _path FROM $(reexport_glob)
		WHERE _time <= now() - INTERVAL $REEXPORT_MIN_AGE_MINUTES MINUTE
		  AND _path NOT IN (SELECT path FROM werag_archive.reexport_done)
		ORDER BY _time"); then
		log "re-export requests not listed"
		return 1
	fi
	mapfile -t markers <<<"$listing"
	for marker in "${markers[@]}"; do
		[[ -n "$marker" ]] || continue
		ids=$(marker_ids "$marker")
		# 1. Langfuse must have finished deleting
		left=0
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
		# 2.-3. every archived day holding one of the ids, rewritten from itself
		ok=1
		for table in "${TABLES[@]}"; do
			if ! listing=$(archive_days_with "$table" "$ids"); then
				log "re-export $marker: $table archive not readable"
				ok=0
				continue
			fi
			mapfile -t days <<<"$listing"
			for day in "${days[@]}"; do
				[[ -n "$day" ]] || continue
				rewrite_without "$table" "$day" "$ids" || { log "re-export $table $day failed"; ok=0; }
			done
			scrub_tmp "$table" || ok=0
			# the ids are gone from the day files and from every temporary copy
			if ! listing=$(archive_days_with "$table" "$ids") || [[ -n "$listing" ]]; then
				log "re-export $marker: $table still holds its traces (${listing:-unreadable})"
				ok=0
			fi
			if ! listing=$(tmp_with "$table" "$ids") || [[ -n "$listing" ]]; then
				log "re-export $marker: temporary copies of $table still hold its traces (${listing:-unreadable})"
				ok=0
			fi
		done
		if (( ok )); then
			if ch -q "INSERT INTO werag_archive.reexport_done (path) VALUES ($(q "$marker"))"; then
				log "re-export $marker done"
				done_n=$((done_n + 1))
			else
				log "re-export $marker: archive cleaned but not recorded as done (runs again)"
			fi
		fi
	done
	if (( ${#markers[@]} > 0 )) && [[ -n "${markers[0]}" ]]; then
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
