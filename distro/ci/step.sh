#!/bin/sh
#
# Run one CI step with its output saved in a log file.  When it fails,
# show the end of the log and the first errors in it, and report those
# as a GitHub Actions annotation too, so a failure can be read on the
# run's summary page without opening the whole log.
#
# Usage: distro/ci/step.sh [-q] NAME LOG command [arg...]
#   -q  show only the build's progress lines (">>>") while it runs,
#       rather than all of its output; for world builds, whose logs run
#       to a hundred megabytes

set -u

quiet=
if [ "${1:-}" = -q ]; then
	quiet=yes
	shift
fi
if [ $# -lt 3 ]; then
	sed -n '8,11p' "$0" >&2
	exit 2
fi
name=$1 log=$2
shift 2

mkdir -p "$(dirname "$log")"
start=$(date +%s)
echo ">>> $name: $*"
# POSIX sh has no pipefail, so the command leaves its status in a file.
{ "$@" 2>&1; echo $? > "$log.status"; } | tee "$log" | {
	if [ -n "$quiet" ]; then
		grep --line-buffered '^>>>' || :
	else
		cat
	fi
}
status=$(cat "$log.status" 2>/dev/null || echo 1)
rm -f "$log.status"
took=$(( $(date +%s) - start ))
took="$((took / 60))m$((took % 60))s"

if [ "$status" -eq 0 ]; then
	echo ">>> $name: done in $took"
	exit 0
fi

echo ">>> $name: failed with status $status after $took"
if [ -n "$quiet" ]; then
	echo ">>> The end of $log:"
	tail -n 200 "$log"
fi

# The first errors: compiler and linker errors and failing tests; then
# missing files and make's own messages; failing that, the end of the log.
errors=$(grep -E -m 25 \
    -e 'error:|Error:|ERROR:|undefined reference|undefined symbol' \
    -e '^--- FAIL|^FAIL|_test\.go:[0-9]+:|^panic:|^FAILED' \
    "$log" | cut -c1-400)
if [ -z "$errors" ]; then
	errors=$(grep -E -m 25 \
	    -e 'No such file or directory|not found|Permission denied' \
	    -e '\*\*\* \[|^bmake.*: stopped|^make.*: stopped' \
	    "$log" | cut -c1-400)
fi
if [ -z "$errors" ]; then
	errors=$(tail -n 25 "$log" | cut -c1-400)
fi
if [ "${GITHUB_ACTIONS:-}" = true ]; then
	# Annotations take one line: escape %, CR and LF as GitHub asks.
	message=$(printf '%s\n' "$errors" | head -c 6000 |
	    sed -e 's/%/%25/g' -e 's/\r//g' | awk '{ printf "%s%%0A", $0 }')
	echo "::error title=$name failed (status $status, after $took)::$message"
fi
exit "$status"
