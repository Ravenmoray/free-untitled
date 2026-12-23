#!/bin/sh
#
# Check the system services and the distribution's own scripts and
# manual pages: Go formatting, vet for Linux and FreeBSD, the tests with
# the race detector, and a build of ut, utd and ut-home for amd64 and
# arm64.  Needs Go, and mandoc for the manual pages.
#
# Usage: distro/ci/services.sh [LOGDIR]

set -eu

SRCDIR=$(cd "$(dirname "$0")/../.." && pwd)
LOGDIR=${1:-$SRCDIR/../ci-logs}
STEP="$SRCDIR/distro/ci/step.sh"
mkdir -p "$LOGDIR"
LOGDIR=$(cd "$LOGDIR" && pwd)

cd "$SRCDIR/distro/services"
unformatted=$(gofmt -l .)
if [ -n "$unformatted" ]; then
	echo "Not formatted with gofmt:"
	echo "$unformatted"
	if [ "${GITHUB_ACTIONS:-}" = true ]; then
		for f in $unformatted; do
			echo "::error file=distro/services/$f,title=gofmt::Run gofmt -w on this file."
		done
	fi
	exit 1
fi
"$STEP" "go vet (linux)" "$LOGDIR/vet-linux.log" go vet ./...
GOOS=freebsd GOARCH=amd64 \
    "$STEP" "go vet (freebsd/amd64)" "$LOGDIR/vet-amd64.log" go vet ./...
GOOS=freebsd GOARCH=arm64 \
    "$STEP" "go vet (freebsd/arm64)" "$LOGDIR/vet-arm64.log" go vet ./...
"$STEP" "Go tests" "$LOGDIR/go-test.log" go test -race ./...
for arch in amd64 arm64; do
	"$STEP" "Build services ($arch)" "$LOGDIR/services-$arch.log" \
	    ./build.sh -a "$arch" "$LOGDIR/services-$arch"
done

cd "$SRCDIR"
"$STEP" "Shell syntax" "$LOGDIR/sh.log" sh -c '
	for f in distro/*.sh distro/ci/*.sh distro/services/build.sh \
	    distro/services/rc.d/utd distro/services/libexec/ut-console \
	    distro/services/etc/profile.d/ut-home.sh usr.bin/doas/sudo.sh \
	    distro/desktop/build.sh; do
		sh -n "$f" || exit 1
	done'
"$STEP" "Python syntax" "$LOGDIR/python.log" \
    python3 -c "import ast, sys; [ast.parse(open(f).read(), f) for f in sys.argv[1:]]" \
    distro/test/vm.py distro/desktop/wallpaper.py
if command -v mandoc >/dev/null 2>&1; then
	"$STEP" "Manual pages" "$LOGDIR/mandoc.log" \
	    mandoc -Tlint -W warning lib/libpam/modules/pam_ut_home/pam_ut_home.8 \
	    usr.bin/doas/sudo.8
else
	echo ">>> mandoc isn't installed, so the manual pages weren't checked"
fi
