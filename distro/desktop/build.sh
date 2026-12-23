#!/bin/sh
#
# Make the desktop preview image from a test image: install the desktop
# packages in a virtual machine, add the desktop's settings, and set up
# a demo account that the sign-in screen signs in by itself.
#
# Usage: distro/desktop/build.sh [-s size] [-l log] base.img output.img
#   base.img    an amd64 image made by distro/mkimage.sh -c
#   output.img  the preview image, raw; with a .qcow2 name, a qcow2
#               image on top of base.img, which must then stay put
#   -s          the image's size (default: 16G); its pool grows to fill
#               it on first boot
#   -l          where the virtual machine's console goes
#               (default: output.img with .log in place of its suffix)
#
# Needs QEMU and network access to pkg.FreeBSD.org.  An HTTPS proxy on
# this machine, in HTTPS_PROXY, is passed on to the virtual machine with
# the CA certificates in SSL_CERT_FILE; the image doesn't keep either.
#
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
SIZE=16G
LOG=
usage()
{
	sed -n 's/^# Usage: /usage: /p' "$0" >&2
	exit 2
}
while getopts l:s: opt; do
	case $opt in
	l) LOG=$OPTARG ;;
	s) SIZE=$OPTARG ;;
	*) usage ;;
	esac
done
shift $((OPTIND - 1))
[ $# -eq 2 ] || usage
BASE=$(realpath "$1")
OUTPUT=$2
[ -n "$LOG" ] || LOG=${OUTPUT%.*}.log

# Beside the output: the virtual machine's disk grows to several GB.
WORK=$(mktemp -d "$(dirname "$OUTPUT")/.desktop-build.XXXXXX")
SERVER_PID=
cleanup()
{
	[ -z "$SERVER_PID" ] || kill "$SERVER_PID" 2>/dev/null || true
	rm -rf "$WORK"
}
trap cleanup EXIT INT TERM

echo ">>> Preparing the settings"
mkdir -p "$WORK/serve" "$WORK/files"
cp -R "$HERE/files/." "$WORK/files/"
python3 "$HERE/wallpaper.py" \
    "$WORK/files/usr/local/share/wallpapers/Untitled/contents/images/2560x1600.png"
tar -C "$WORK/files" --owner=0 --group=0 --mode=u=rwX,go=rX \
    -cf "$WORK/serve/files.tar" usr
cp "$HERE/packages" "$WORK/serve/"

# A file server for the virtual machine, which reaches this machine's
# loopback address as 10.0.2.2.
PORT=$(python3 -c 'import socket; s = socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1])')
python3 -m http.server --bind 127.0.0.1 --directory "$WORK/serve" "$PORT" \
    > "$WORK/http.log" 2>&1 &
SERVER_PID=$!

PROXY=
proxy=${HTTPS_PROXY:-${https_proxy:-}}
case $proxy in
http://127.0.0.1:*|http://localhost:*)
	port=${proxy##*:}
	PROXY=http://10.0.2.2:${port%/}
	cp "${SSL_CERT_FILE:-/etc/ssl/certs/ca-certificates.crt}" "$WORK/serve/ca.pem"
	;;
?*)
	echo "HTTPS_PROXY must be on this machine (http://127.0.0.1:PORT)" >&2
	exit 1
	;;
esac
cat "$HERE/packages.cmds" "$HERE/configure.cmds" |
    sed -e "s|@SERVER@|http://10.0.2.2:$PORT|g" -e "s|@PROXY@|$PROXY|g" \
    > "$WORK/setup.cmds"

echo ">>> Installing the desktop in a virtual machine"
case $OUTPUT in
*.qcow2) DISK=$OUTPUT ;;
*)	 DISK=$WORK/desktop.qcow2 ;;
esac
rm -f "$DISK"
qemu-img create -q -f qcow2 -F raw -b "$BASE" "$DISK" "$SIZE"
python3 "$HERE/../test/vm.py" "$DISK" "$LOG" --keep --check \
    --work "$WORK" --script "$WORK/setup.cmds"

if [ "$DISK" != "$OUTPUT" ]; then
	echo ">>> Writing $OUTPUT"
	qemu-img convert -O raw "$DISK" "$OUTPUT"
fi
echo ">>> Done: $OUTPUT"
