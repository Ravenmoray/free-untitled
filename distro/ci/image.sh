#!/bin/sh
#
# Build, make, test and pack a test image, the way CI does.  Each stage
# needs the ones before it to have run, now or earlier.
#
# Usage: distro/ci/image.sh ARCH OUTDIR STAGE...
#   build  build world and kernel with distro/build.sh
#   image  make OUTDIR/<id>-ARCH.img with distro/mkimage.sh -c
#   test   boot the image and run distro/test/smoke.cmds in it
#   pack   compress the image to OUTDIR/<id>-ARCH.img.zst, with its
#          SHA-256 sum
#
# For example: distro/ci/image.sh arm64 ../ci build image test
# Logs go to OUTDIR/logs.  OBJDIR is as for distro/build.sh.

set -eu

SRCDIR=$(cd "$(dirname "$0")/../.." && pwd)
. "$SRCDIR/distro/distro.conf"
STEP="$SRCDIR/distro/ci/step.sh"

if [ $# -lt 3 ]; then
	sed -n '6,14p' "$0" >&2
	exit 2
fi
ARCH=$1
mkdir -p "$2/logs"
OUT=$(cd "$2" && pwd)
shift 2
case $ARCH in
amd64) VMFLAGS= ;;
arm64) VMFLAGS=--arm64 ;;
*) echo "image.sh: unsupported architecture: $ARCH" >&2; exit 2 ;;
esac
IMAGE="$OUT/$DISTRO_ID-$ARCH.img"

for stage; do
	case $stage in
	build)
		"$STEP" -q "Build world and kernel ($ARCH)" \
		    "$OUT/logs/build-$ARCH.log" \
		    "$SRCDIR/distro/build.sh" -a "$ARCH" buildworld buildkernel
		if command -v ccache >/dev/null 2>&1; then
			ccache -s || :
		fi
		;;
	image)
		"$STEP" -q "Make the image ($ARCH)" "$OUT/logs/image-$ARCH.log" \
		    "$SRCDIR/distro/mkimage.sh" -a "$ARCH" -c "$IMAGE"
		;;
	test)
		# vm.py reports a failure as an annotation on the script's line.
		echo ">>> Test the image ($ARCH)"
		{
			# set -e would leave before the status is kept.
			status=0
			python3 "$SRCDIR/distro/test/vm.py" "$IMAGE" \
			    "$OUT/logs/console-$ARCH.log" $VMFLAGS --check \
			    --script "$SRCDIR/distro/test/smoke.cmds" \
			    --work "$OUT/vm-$ARCH" || status=$?
			echo $status > "$OUT/logs/test-$ARCH.status"
		} 2>&1 | tee "$OUT/logs/test-$ARCH.out"
		status=$(cat "$OUT/logs/test-$ARCH.status")
		rm -rf "$OUT/logs/test-$ARCH.status" "$OUT/vm-$ARCH"
		[ "$status" -eq 0 ] || exit "$status"
		;;
	pack)
		echo ">>> Compress the image ($ARCH)"
		rm -f "$IMAGE.zst"
		zstd -q -T0 -10 "$IMAGE" -o "$IMAGE.zst"
		(cd "$OUT" && sha256sum "$(basename "$IMAGE").zst" \
		    > "$(basename "$IMAGE").zst.sha256")
		ls -l "$IMAGE" "$IMAGE.zst"
		;;
	*)
		echo "image.sh: unknown stage: $stage" >&2
		exit 2
		;;
	esac
done
