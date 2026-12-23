#!/bin/sh
#
# Install what building and testing the distribution on Ubuntu 24.04
# needs: the toolchain from distro/README.md, and QEMU with its UEFI
# firmware for booting the images.  Go comes separately (CI uses
# actions/setup-go).  Run as root.
#
# Usage: distro/ci/setup-ubuntu.sh

set -eu

LLVM=21		# the LLVM version FreeBSD 15.2 ships; see distro/README.md

. /etc/os-release
if [ "${VERSION_CODENAME:-}" != noble ]; then
	echo "setup-ubuntu.sh: written for Ubuntu 24.04 (noble), not ${PRETTY_NAME:-this system}" >&2
fi

curl -fsSL https://apt.llvm.org/llvm-snapshot.gpg.key \
    -o /etc/apt/trusted.gpg.d/apt.llvm.org.asc
echo "deb https://apt.llvm.org/$VERSION_CODENAME/ llvm-toolchain-$VERSION_CODENAME-$LLVM main" \
    > /etc/apt/sources.list.d/llvm-$LLVM.list
apt-get update -q
DEBIAN_FRONTEND=noninteractive apt-get install -yq --no-install-recommends \
    clang-$LLVM lld-$LLVM llvm-$LLVM \
    bmake libarchive-dev libbz2-dev zlib1g-dev flex m4 time ccache zstd \
    qemu-system-x86 qemu-system-arm qemu-utils ovmf qemu-efi-aarch64
