#!/bin/sh
#
# Cross-compile the system services for FreeBSD.
#
# Usage: distro/services/build.sh [-a amd64|arm64] OUTDIR
#
# Writes OUTDIR/ut, OUTDIR/utd and OUTDIR/ut-sign-in.  Needs Go 1.24 or
# newer on any host.

set -eu

DIR=$(cd "$(dirname "$0")" && pwd)
ARCH=amd64
while getopts a: opt; do
	case $opt in
	a) ARCH=$OPTARG ;;
	*) sed -n '4,7p' "$0" >&2; exit 2 ;;
	esac
done
shift $((OPTIND - 1))
[ $# -eq 1 ] || { sed -n '4,7p' "$0" >&2; exit 2; }
mkdir -p "$1"
OUT=$(cd "$1" && pwd)

case $ARCH in
amd64|arm64) ;;
*) echo "services/build.sh: unsupported architecture: $ARCH" >&2; exit 2 ;;
esac

cd "$DIR"
for cmd in ut utd ut-sign-in; do
	CGO_ENABLED=0 GOOS=freebsd GOARCH=$ARCH \
	    go build -trimpath -ldflags=-s -o "$OUT/$cmd" "./cmd/$cmd"
done
echo "services/build.sh: built ut, utd and ut-sign-in in $OUT for freebsd/$ARCH"
