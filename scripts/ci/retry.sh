#!/usr/bin/env bash
# Run a command again when it fails, waiting longer each time.
#
#   scripts/ci/retry.sh <command> [args...]
#
# RETRY_ATTEMPTS  how many times to run it (default 6)
# RETRY_DELAY     seconds before the second attempt, doubled each time (default 5)
#
# SignPath refuses a re-run, so one failed download in a tag build means a new
# tag build from the start. The command must be safe to run again after it
# stopped partway.
set -uo pipefail

if [[ $# -eq 0 ]]; then
	echo "usage: $0 <command> [args...]" >&2
	exit 2
fi

attempts=${RETRY_ATTEMPTS:-6}
delay=${RETRY_DELAY:-5}

for ((i = 1; ; i++)); do
	"$@" && exit 0
	status=$?
	if ((i >= attempts)); then
		echo "failed after $i attempts (exit $status): $1" >&2
		exit "$status"
	fi
	echo "attempt $i of $attempts failed (exit $status), trying again in ${delay}s: $1" >&2
	sleep "$delay"
	delay=$((delay * 2))
done
