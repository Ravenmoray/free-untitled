#!/bin/sh
#
# Build the distribution's base system on FreeBSD or Linux.
#
# Usage: distro/build.sh [-a amd64|arm64] [-j N] target...
#   distro/build.sh buildworld buildkernel
#   distro/build.sh -a arm64 buildworld buildkernel
#
# Environment:
#   OBJDIR        Where build output goes (default: ../obj next to the source)
#   LLVM_BINDIR   Linux only: host and cross toolchain
#                 (default: /usr/lib/llvm-21/bin)
#
# On Linux this needs clang and lld 21, the LLVM version FreeBSD 15.2 ships
# (its C++ headers break with older compilers under FreeBSD's warning
# flags), plus bmake, libarchive-dev, flex, m4 and time, and ccache to
# speed up rebuilds.  On Ubuntu 24.04, clang 21 comes from apt.llvm.org;
# see distro/README.md.

set -eu

SRCDIR=$(cd "$(dirname "$0")/.." && pwd)
ARCH=amd64
JOBS=$(getconf _NPROCESSORS_ONLN 2>/dev/null || getconf NPROCESSORS_ONLN 2>/dev/null || echo 1)

while getopts a:j: opt; do
	case $opt in
	a) ARCH=$OPTARG ;;
	j) JOBS=$OPTARG ;;
	*) sed -n '3,9p' "$0" >&2; exit 2 ;;
	esac
done
shift $((OPTIND - 1))
[ $# -gt 0 ] || { sed -n '3,9p' "$0" >&2; exit 2; }

case $ARCH in
amd64) TARGET=amd64 TARGET_ARCH=amd64 ;;
arm64) TARGET=arm64 TARGET_ARCH=aarch64 ;;
*) echo "build.sh: unsupported architecture: $ARCH" >&2; exit 2 ;;
esac

export MAKEOBJDIRPREFIX="${OBJDIR:-$(dirname "$SRCDIR")/obj}"
mkdir -p "$MAKEOBJDIRPREFIX"

set -- -j"$JOBS" TARGET=$TARGET TARGET_ARCH=$TARGET_ARCH \
    SRCCONF="$SRCDIR/distro/src.conf" \
    -DWITH_DISK_IMAGE_TOOLS_BOOTSTRAP "$@"

case $(uname -s) in
FreeBSD)
	if [ -x /usr/local/bin/ccache ]; then
		set -- -DWITH_CCACHE_BUILD "$@"
	fi
	exec make -C "$SRCDIR" "$@"
	;;
*)
	if command -v ccache >/dev/null 2>&1; then
		set -- -DWITH_CCACHE_BUILD CCACHE_BIN="$(command -v ccache)" "$@"
	fi
	LLVM_BINDIR=${LLVM_BINDIR:-/usr/lib/llvm-21/bin}
	exec "$SRCDIR/tools/build/make.py" \
	    --host-bindir="$LLVM_BINDIR" --host-compiler-type=clang \
	    --cross-bindir="$LLVM_BINDIR" "$@"
	;;
esac
