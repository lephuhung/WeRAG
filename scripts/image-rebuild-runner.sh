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
[ "$status" = ok ] && say "✔ xong" || say "✖ lỗi"
finish
