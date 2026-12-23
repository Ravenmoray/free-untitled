#!/bin/sh
#
# Make a bootable GPT disk image from a finished distro/build.sh build.
# It works without root access, on FreeBSD or Linux, the same way
# release/tools/vmimage.subr does: install into a staging directory with
# -DNO_ROOT, then build the file systems from the install's METALOG.
#
# The root file system is ZFS, laid out like FreeBSD's own VM images,
# because snapshots and undo depend on it.  The services' history has a
# dataset of its own, outside the boot environments, so it stays whole
# when an update switches the system to a new one.  The system services
# (distro/services) are included and enabled when Go is available.
#
# Usage: distro/mkimage.sh [-a amd64|arm64] [-s size] [-c] output.img
#   -a  architecture (default: amd64)
#   -s  size of the ZFS pool, as makefs(8) takes it (default: 6g)
#   -c  send the console to the serial port too, for headless testing
#
# The image has no root password.  It is for testing, not for release.

set -eu

SRCDIR=$(cd "$(dirname "$0")/.." && pwd)
. "$SRCDIR/distro/distro.conf"

ARCH=amd64
SIZE=6g
SERIAL=

usage()
{
	sed -n '12,15p' "$0" >&2
	exit 2
}

while getopts a:cs: opt; do
	case $opt in
	a) ARCH=$OPTARG ;;
	c) SERIAL=yes ;;
	s) SIZE=$OPTARG ;;
	*) usage ;;
	esac
done
shift $((OPTIND - 1))
[ $# -eq 1 ] || usage
mkdir -p "$(dirname "$1")"
OUTPUT="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"

case $ARCH in
amd64) TARGET=amd64 TARGET_ARCH=amd64 EFINAME=BOOTX64.EFI ;;
arm64) TARGET=arm64 TARGET_ARCH=aarch64 EFINAME=BOOTAA64.EFI ;;
*) echo "mkimage.sh: unsupported architecture: $ARCH" >&2; exit 2 ;;
esac

OBJDIR=${OBJDIR:-$(dirname "$SRCDIR")/obj}
WORLDTMP="$OBJDIR$SRCDIR/$TARGET.$TARGET_ARCH/tmp"
WORK="$OBJDIR/image.$ARCH"
ROOT="$WORK/root"

# Use the makefs and mkimg the build bootstrapped, falling back to the
# host's own on FreeBSD.
find_tool()
{
	local found

	found=$(find "$WORLDTMP/legacy" -name "$1" -type f -perm -u+x \
	    2>/dev/null | head -1)
	if [ -z "$found" ]; then
		found=$(command -v "$1" 2>/dev/null || :)
	fi
	if [ -z "$found" ]; then
		echo "mkimage.sh: no $1 found; build with distro/build.sh first" >&2
		exit 1
	fi
	echo "$found"
}
MAKEFS=$(find_tool makefs)
MKIMG=$(find_tool mkimg)

# Record a file or directory we added in the METALOG, so makefs gives it
# the right owner and mode.
metalog_add()
{
	local path=$1 mode=${2:-} type

	if [ -d "$ROOT/$path" ]; then
		type=dir; mode=${mode:-0755}
	else
		type=file; mode=${mode:-0644}
	fi
	echo "./$path type=$type uname=root gname=wheel mode=$mode" \
	    >> "$ROOT/METALOG"
}

echo ">>> Installing $DISTRO_NAME ($ARCH) into $ROOT"
rm -rf "$WORK"
mkdir -p "$ROOT" "$WORK/esp/EFI/BOOT"
"$SRCDIR/distro/build.sh" -a "$ARCH" installworld installkernel \
    distribution DESTDIR="$ROOT" -DNO_ROOT

if command -v go >/dev/null 2>&1; then
	echo ">>> Building the system services"
	"$SRCDIR/distro/services/build.sh" -a "$ARCH" "$WORK/services"
	mkdir -p "$ROOT/usr/local/sbin" "$ROOT/usr/local/bin" \
	    "$ROOT/usr/local/libexec" "$ROOT/usr/local/etc/rc.d"
	cp "$WORK/services/utd" "$ROOT/usr/local/sbin/utd"
	cp "$WORK/services/ut" "$ROOT/usr/local/bin/ut"
	# Run by pam_ut_home as people sign in and change their passwords.
	cp "$WORK/services/ut-home" "$ROOT/usr/local/libexec/ut-home"
	cp "$SRCDIR/distro/services/rc.d/utd" "$ROOT/usr/local/etc/rc.d/utd"
	metalog_add usr/local/sbin/utd 0555
	metalog_add usr/local/bin/ut 0555
	metalog_add usr/local/libexec/ut-home 0555
	metalog_add usr/local/etc/rc.d/utd 0555
	# The console's sign-in runs the setup assistant until the computer
	# is set up; see ut-console.
	cp "$SRCDIR/distro/services/libexec/ut-console" \
	    "$ROOT/usr/local/libexec/ut-console"
	metalog_add usr/local/libexec/ut-console 0555
	# After an SSH key sign-in, ask for the password to unlock an
	# encrypted home folder.  The keys are in /etc/ssh/keys, and
	# /etc/ssh/home-keys links to the ~/.ssh/authorized_keys of those
	# who turned it on ("ut ssh-keys allow-home-file").
	cp "$SRCDIR/distro/services/etc/profile.d/ut-home.sh" \
	    "$ROOT/etc/profile.d/ut-home.sh"
	metalog_add etc/profile.d/ut-home.sh
	mkdir -p "$ROOT/etc/ssh/keys" "$ROOT/etc/ssh/home-keys"
	metalog_add etc/ssh/keys 0755
	metalog_add etc/ssh/home-keys 0755
	printf '%s\n' '' '#' \
	    "# $DISTRO_NAME: the console's sign-in, which runs the setup assistant" \
	    '# until the computer is set up.  See /usr/local/libexec/ut-console.' \
	    '#' \
	    'ut.Pc|Pc console with the setup assistant:\' \
	    '	:al=root:lo=/usr/local/libexec/ut-console:tc=Pc:' \
	    'ut.3wire|3-wire serial console with the setup assistant:\' \
	    '	:al=root:lo=/usr/local/libexec/ut-console:tc=3wire:' \
	    >> "$ROOT/etc/gettytab"
	sed -e 's|^\(ttyv0[[:space:]]*"/usr/libexec/getty \)Pc"|\1ut.Pc"|' \
	    -e 's|^\(ttyu0[[:space:]]*"/usr/libexec/getty \)3wire"|\1ut.3wire"|' \
	    "$ROOT/etc/ttys" > "$WORK/ttys"
	grep -q '^ttyv0.*getty ut\.Pc"' "$WORK/ttys" &&
	    grep -q '^ttyu0.*getty ut\.3wire"' "$WORK/ttys" ||
	    { echo "mkimage.sh: /etc/ttys isn't as expected" >&2; exit 1; }
	cat "$WORK/ttys" > "$ROOT/etc/ttys"
	SERVICES=yes
else
	echo ">>> Go isn't installed, so the image won't include the system services"
	SERVICES=
fi

echo ">>> Configuring the image"
mkdir -p "$ROOT/boot/efi"
cat > "$ROOT/etc/fstab" <<EOF
# Device		Mountpoint	FStype	Options	Dump	Pass#
/dev/gpt/efiboot0	/boot/efi	msdosfs	rw	2	2
EOF
cat > "$ROOT/etc/rc.conf" <<EOF
hostname="$DISTRO_ID"
zfs_enable="YES"
zpool_reguid="zroot"
zpool_upgrade="zroot"
ifconfig_DEFAULT="DHCP inet6 accept_rtadv"
growfs_enable="YES"
# A crash dump would hold the keys of unlocked home folders: see
# 'ut crash-dumps' to save them encrypted while chasing a crash.
dumpdev="NO"
EOF
if [ -n "$SERVICES" ]; then
	echo 'utd_enable="YES"' >> "$ROOT/etc/rc.conf"
fi
echo 'zfs_load="YES"' > "$ROOT/boot/loader.conf"
if [ -n "$SERIAL" ]; then
	# The kernel uses both consoles, serial first.
	cat >> "$ROOT/boot/loader.conf" <<-EOF
	boot_multicons="YES"
	boot_serial="YES"
	EOF
	# So do the BIOS boot blocks and loader.  The UEFI loader finds the
	# serial port itself when the firmware uses it, as virtual machines'
	# firmware does.  console= in loader.conf can't serve both: the two
	# loaders have different consoles, and a name one of them lacks is
	# reported as an error at every menu redraw.
	echo "-Dh" > "$ROOT/boot.config"
	metalog_add boot.config
	# Tests sign in as root at the console, so test images start out set
	# up; a test that wants the setup assistant runs 'ut setup restart'.
	if [ -n "$SERVICES" ]; then
		mkdir -p "$ROOT/var/db/utd"
		echo "Set up for testing by mkimage.sh -c" > "$ROOT/var/db/utd/setup-done"
		metalog_add var/db/utd 0750
		metalog_add var/db/utd/setup-done
	fi
fi
# growfs(7) only runs on the first boot.
: > "$ROOT/firstboot"
for f in etc/fstab etc/rc.conf boot/loader.conf firstboot; do
	metalog_add "$f"
done
metalog_add boot/efi

# Directories created outside the install, such as by distribution, are
# not always in the METALOG.
grep 'type=dir' "$ROOT/METALOG" | cut -d ' ' -f 1 | sort -u \
    > "$WORK/metalog.dirs"
(cd "$ROOT" && find . -mindepth 1 -type d) | sort |
    comm -23 - "$WORK/metalog.dirs" | while read -r dir; do
	metalog_add "${dir#./}"
    done
env LC_ALL=C sort -u "$ROOT/METALOG" > "$WORK/METALOG"

echo ">>> Building the ZFS pool ($SIZE)"
# Compressed as bsdinstall's pools are.  makefs writes the files below
# uncompressed; what's written later, such as packages, is compressed.
(cd "$ROOT" && "$MAKEFS" -t zfs -B little -D -N "$ROOT/etc" -s "$SIZE" \
    -o poolname=zroot -o bootfs=zroot/ROOT/default -o rootpath=/ \
    -o 'fs=zroot;mountpoint=none;compression=lz4' \
    -o 'fs=zroot/ROOT;mountpoint=none' \
    -o 'fs=zroot/ROOT/default;mountpoint=/;canmount=noauto' \
    -o 'fs=zroot/home;mountpoint=/home' \
    -o 'fs=zroot/tmp;mountpoint=/tmp;exec=on;setuid=off' \
    -o 'fs=zroot/usr;mountpoint=/usr;canmount=off' \
    -o 'fs=zroot/usr/ports;setuid=off' \
    -o 'fs=zroot/usr/src' \
    -o 'fs=zroot/usr/obj' \
    -o 'fs=zroot/var;mountpoint=/var;canmount=off' \
    -o 'fs=zroot/var/audit;setuid=off;exec=off' \
    -o 'fs=zroot/var/db;canmount=off' \
    -o 'fs=zroot/var/db/utd;setuid=off;exec=off' \
    -o 'fs=zroot/var/crash;setuid=off;exec=off' \
    -o 'fs=zroot/var/log;setuid=off;exec=off' \
    -o 'fs=zroot/var/mail;atime=on' \
    -o 'fs=zroot/var/tmp;setuid=off' \
    "$WORK/zroot.zfs" "$WORK/METALOG")

echo ">>> Building the EFI system partition"
cp "$ROOT/boot/loader.efi" "$WORK/esp/EFI/BOOT/$EFINAME"
"$MAKEFS" -t msdos -o fat_type=32 -o sectors_per_cluster=1 \
    -o volume_label=EFISYS -s 260m "$WORK/esp.img" "$WORK/esp"

echo ">>> Partitioning $OUTPUT"
case $ARCH in
amd64)
	# Boots from BIOS through gptzfsboot, and from UEFI.
	"$MKIMG" -s gpt -b "$ROOT/boot/pmbr" \
	    -p freebsd-boot/bootfs:="$ROOT/boot/gptzfsboot" \
	    -p efi/efiboot0:="$WORK/esp.img" \
	    -p freebsd-zfs/zroot:="$WORK/zroot.zfs" \
	    -o "$OUTPUT"
	;;
arm64)
	"$MKIMG" -s gpt \
	    -p efi/efiboot0:="$WORK/esp.img" \
	    -p freebsd-zfs/zroot:="$WORK/zroot.zfs" \
	    -o "$OUTPUT"
	;;
esac

echo ">>> Done: $OUTPUT"
