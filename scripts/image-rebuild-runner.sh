#!/usr/bin/env bash
# Run the image rebuilds a SuperAdmin queued with the "Dựng lại image"
# button of a Telegram alert. The backend has no Docker: it only queues the
# job; this runner, on the Docker host (cron every minute), claims it
# through the API, and for each service:
#
#   1. builds the image from a clean checkout of HEAD (a temporary git
#      worktree: uncommitted work in /home/WeRAG never goes into the image;
#      the source stamp is HEAD's) with scripts/build-image.sh;
#   2. recreates the service's container alone from this repo's
#      docker-compose.yml (its mounts and .env), --no-deps;
#   3. frontend: warms the public pages (scripts/warm-frontend.sh).
#
# Then it records a fresh image check (scripts/check-images.sh --report,
# which clears the alert when every image is current) and reports the result
# with the log tail; the SuperAdmin is told in the Telegram chat.
#
# A job of kind sync_run (the "Chạy lại đồng bộ" button after a failed or
# stale vbpl.vn / Đảng sync) builds nothing: it runs the one sync service's
# /usr/local/bin/sync.sh once in its running container (docker exec, the
# container's own environment; sync.sh records its run in legal_sync_runs
# like a scheduled one) under WERAG_SYNC_RUN_TIMEOUT seconds (default 9000,
# below the backend's 3-hour limit for a running job; timeout runs inside
# the container so the sync itself is stopped, not only docker exec). The
# job fails when sync.sh exits non-zero, times out, or skipped the run
# ("skip: …": its lock is held by a scheduled run, exit 0 but nothing ran).
#
#   image-rebuild-runner.sh            claim one job and run it (silent when none)
#
# Credentials: WERAG_API (default http://127.0.0.1:18080/api/v1) and
# WERAG_API_KEY (platform organization, ingest), from the environment or
# WERAG_IMAGE_CHECK_ENV (default ~/.werag-secrets/image-check.env), as for
# scripts/check-images.sh. DOCKER as in scripts/build-image.sh.
# WERAG_REBUILD_CHECK=0 skips the fresh image check (a dry run with a fake
# DOCKER must not record a check).
#
# crontab (orca):
#   * * * * * /home/WeRAG/scripts/image-rebuild-runner.sh >>/home/orca/logs/image-rebuild.log 2>&1
set -uo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
REPO=$(cd "$HERE/.." && pwd)
PROJECT=spec-airag-refactor
BUILD_TIMEOUT=${WERAG_REBUILD_TIMEOUT:-1800}
SYNC_RUN_TIMEOUT=${WERAG_SYNC_RUN_TIMEOUT:-9000}
LOCK=${WERAG_REBUILD_LOCK:-$HOME/.cache/werag-image-rebuild.lock}
WT_ROOT=${WERAG_REBUILD_WT_ROOT:-$(dirname "$REPO")/WeRAG-wt}

mkdir -p "$(dirname "$LOCK")"
exec 9>"$LOCK"
flock -n 9 || exit 0 # a rebuild is running

env_file=${WERAG_IMAGE_CHECK_ENV:-$HOME/.werag-secrets/image-check.env}
if [ -f "$env_file" ]; then
	set -a
	# shellcheck disable=SC1090
	. "$env_file"
	set +a
fi
API=${WERAG_API:-http://127.0.0.1:18080/api/v1}
if [ -z "${WERAG_API_KEY:-}" ]; then
	echo "image-rebuild-runner: WERAG_API_KEY is not set ($env_file)" >&2
	exit 2
fi

api() { # api PATH [JSON-FILE] → body in $resp, HTTP code in $code
	local path=$1 data=${2:-}
	local args=(-sS -m 30 -o "$tmp/resp" -w '%{http_code}' -X POST -H "X-API-Key: $WERAG_API_KEY")
	[ -n "$data" ] && args+=(-H 'Content-Type: application/json' --data-binary "@$data")
	: >"$tmp/resp"
	code=$(curl "${args[@]}" "$API$path") || code=000
	resp=$(cat "$tmp/resp" 2>/dev/null)
}

tmp=$(mktemp -d)
wt=""
job=""
cleanup() {
	if [ -n "$wt" ] && [ -d "$wt" ]; then
		git -C "$REPO" worktree remove --force "$wt" >/dev/null 2>&1 || rm -rf "$wt"
		git -C "$REPO" worktree prune >/dev/null 2>&1
	fi
	rm -rf "$tmp"
}
trap cleanup EXIT

api /system/image-rebuilds/claim
case "$code" in
204) exit 0 ;;
200) ;;
*)
	echo "image-rebuild-runner: claim failed (HTTP $code): $resp" >&2
	exit 2
	;;
esac
job=$(jq -r '.data.id // empty' <<<"$resp")
services=$(jq -r '.data.services[]? // empty' <<<"$resp")
kind=$(jq -r '.data.kind // "rebuild"' <<<"$resp")
if ! [[ "$job" =~ ^[0-9]+$ ]]; then
	echo "image-rebuild-runner: unexpected claim answer: $resp" >&2
	exit 2
fi

log="$tmp/log"
status=failed
commit=""
revision=0
say() { echo "$(date '+%H:%M:%S') $*" | tee -a "$log"; }

finish() {
	jq -n --arg status "$status" --arg commit "$commit" --argjson rev "${revision:-0}" \
		--arg log "$(tail -c 8000 "$log" 2>/dev/null)" \
		'{status: $status, commit: $commit, importer_revision: $rev, log: $log}' >"$tmp/finish.json"
	# the backend may be restarting (app rebuilt): retry for ~5 minutes
	local i
	for i in $(seq 1 30); do
		api "/system/image-rebuilds/$job/finish" "$tmp/finish.json"
		case "$code" in 200 | 400 | 404) break ;; esac
		sleep 10
	done
	[ "$code" = 200 ] || echo "image-rebuild-runner: finish of job $job failed (HTTP $code): $resp" >&2
}
# a crash still reports the job (else it stays "running" for 3 hours)
trap 'say "dừng bất thường"; status=failed; finish; exit 1' INT TERM HUP

if [ -z "${DOCKER:-}" ]; then
	if docker version --format '{{.Server.Version}}' >/dev/null 2>&1; then
		DOCKER=docker
	else
		DOCKER="sudo -n docker"
	fi
fi
read -r -a docker_cmd <<<"$DOCKER"

wait_api() { # the backend answers again after its container was recreated
	local base=${API%/api/v1} i
	say "▶ chờ backend khởi động lại"
	for i in $(seq 1 60); do
		curl -sf -m 5 -o /dev/null "$base/health" && return 0
		sleep 5
	done
	say "✖ backend chưa trả lời sau 5 phút"
	return 1
}

run() { # run STEP CMD… : logged, failing ends the job
	say "▶ $1"
	shift
	if ! timeout "$BUILD_TIMEOUT" "$@" >>"$log" 2>&1; then
		say "✖ lỗi: $*"
		return 1
	fi
}

main() {
	say "Lượt dựng lại #$job: $(echo "$services" | paste -sd, -)"
	local known
	known=$("$HERE/image-sources.sh" list) || return 1
	if [ -z "$services" ]; then
		say "✖ lượt dựng lại không có dịch vụ nào"
		return 1
	fi
	for svc in $services; do
		if ! grep -Fqx -- "$svc" <<<"$known"; then
			say "✖ dịch vụ không có trong scripts/image-sources.sh: $svc"
			return 1
		fi
	done
	commit=$(git -C "$REPO" rev-parse HEAD) || return 1
	mkdir -p "$WT_ROOT"
	wt=$(mktemp -d "$WT_ROOT/.image-rebuild-$job-XXXX")
	rmdir "$wt"
	run "checkout sạch HEAD ${commit:0:9}" git -C "$REPO" worktree add --detach "$wt" "$commit" || return 1
	# compose reads .env next to the compose file (variables of the build args)
	[ -f "$REPO/.env" ] && ln -s "$REPO/.env" "$wt/.env"
	revision=$(sed -n 's/^const ImporterRevision = \([0-9][0-9]*\).*/\1/p' "$wt/internal/legalcatalog/revision.go" | head -n 1)
	revision=${revision:-0}

	for svc in $services; do
		run "dựng image $svc" env DOCKER="$DOCKER" WERAG_REPO="$wt" "$wt/scripts/build-image.sh" "$svc" || return 1
		local profile up
		profile=$("$HERE/image-sources.sh" profile "$svc")
		up=("${docker_cmd[@]}" compose -p "$PROJECT" -f "$REPO/docker-compose.yml")
		[ -n "$profile" ] && up+=(--profile "$profile")
		(cd "$REPO" && run "khởi động lại $svc" "${up[@]}" up -d --no-deps --no-build --force-recreate "$svc") || return 1
		if [ "$svc" = app ]; then
			wait_api || return 1
		fi
		if [ "$svc" = frontend ]; then
			run "làm nóng trang frontend" "$REPO/scripts/warm-frontend.sh" || say "(làm nóng chưa xong, trang vẫn chạy)"
		fi
	done
	return 0
}

sync_run() { # one run of a sync container's sync.sh (kind sync_run)
	say "Lượt chạy lại đồng bộ #$job: $(echo "$services" | paste -sd, -)"
	if [ "$(wc -w <<<"$services")" -ne 1 ]; then
		say "✖ lượt chạy lại phải có đúng một dịch vụ"
		return 1
	fi
	local svc=$services container rc
	case "$svc" in
	vbpl-sync | dcs-sync) ;;
	*)
		say "✖ không phải dịch vụ đồng bộ (vbpl-sync, dcs-sync): $svc"
		return 1
		;;
	esac
	container=$("$HERE/image-sources.sh" container "$svc") || return 1
	if [ -z "$container" ]; then
		say "✖ không có tên container của $svc trong scripts/image-sources.sh"
		return 1
	fi
	say "▶ chạy sync.sh trong $container (tối đa ${SYNC_RUN_TIMEOUT} giây)"
	# the outer timeout only guards a docker client that hangs
	timeout -k 60 "$((SYNC_RUN_TIMEOUT + 300))" "${docker_cmd[@]}" exec "$container" \
		timeout -k 60 "$SYNC_RUN_TIMEOUT" /usr/local/bin/sync.sh >"$tmp/sync.out" 2>&1
	rc=$?
	cat "$tmp/sync.out" >>"$log"
	case "$rc" in
	0) ;;
	124 | 137)
		say "✖ sync.sh quá ${SYNC_RUN_TIMEOUT} giây, đã dừng"
		return 1
		;;
	*)
		say "✖ sync.sh lỗi (mã thoát $rc)"
		return 1
		;;
	esac
	# sync.sh exits 0 when it skips (its lock is held, another run is alive)
	if grep -q 'sync: skip: ' "$tmp/sync.out"; then
		say "✖ sync.sh bỏ qua, không chạy gì: $(grep -m 1 'sync: skip: ' "$tmp/sync.out" | sed 's/.*sync: skip: //')"
		return 1
	fi
	return 0
}

case "$kind" in
sync_run)
	sync_run && status=ok
	;;
rebuild)
	if main; then
		status=ok
	fi
	# a fresh check: clears the image alert when every image is current
	if [ "${WERAG_REBUILD_CHECK:-1}" = 0 ]; then
		say "(bỏ qua kiểm tra lại image)"
	elif say "▶ kiểm tra lại image" && (cd "$REPO" && WERAG_IMAGE_CHECK_SCHEDULE="0 0 * * *" "$REPO/scripts/check-images.sh" --report >>"$log" 2>&1); then
		say "✔ mọi image khớp mã nguồn"
	else
		say "kiểm tra image còn báo lệch (xem trang Thu thập dữ liệu)"
	fi
	;;
*)
	say "✖ loại việc không biết: $kind"
	;;
esac
[ "$status" = ok ] && say "✔ xong" || say "✖ lỗi"
finish
