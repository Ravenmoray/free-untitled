# Untitled: a Mac-style desktop built on FreeBSD

"Untitled" is a placeholder name (see [Renaming](#renaming)).

This branch, `distro/main`, is a fork of FreeBSD's `releng/15.2` branch.
It aims to be a desktop operating system that works the way a Mac does —
a global menu bar, a dock, a file manager at the centre, drag-to-install
applications and few settings to manage — for amd64 and arm64 computers.

## Design rules

- **Mac-like in how it works, original in how it looks.** Do not use
  Apple's names, logos, icons, fonts, wallpapers, sounds or other artwork,
  and do not copy their look pixel for pixel.  Apple's fonts are licensed
  only for Apple platforms.  Use open fonts and icon sets, or make new ones.
- **FreeBSD underneath.** `uname` still says FreeBSD, and binary packages
  from pkg.FreeBSD.org must keep working.  The distribution's name shows
  up in user-facing places only.
- **Small, reviewable changes to FreeBSD's own files.** Put new material
  under `distro/` and keep the hooks in FreeBSD's files short, so updates
  from FreeBSD merge cleanly.

## Layout

| Path | Purpose |
|---|---|
| `distro/DESIGN.md` | Goals, architecture and open design questions. |
| `distro/distro.conf` | Name, version and links.  Installed as `/etc/defaults/distro.conf`. |
| `distro/src.conf` | Build options for the base system, see src.conf(5). |
| `distro/build.sh` | Builds world and kernel on FreeBSD or Linux. |
| `distro/mkimage.sh` | Makes a bootable test disk image (ZFS) from a finished build. |
| `distro/services/` | The system services (`utd`) and command line (`ut`). |
| `distro/brand.sh` | Regenerates `distro/branding/` from `distro.conf`. |
| `distro/branding/` | Generated boot menu lettering and login message. |

FreeBSD files changed for branding: `stand/lua/Makefile`,
`stand/defaults/loader.conf`, `release/Makefile`, `libexec/rc/Makefile`,
`libexec/rc/rc.d/os-release`, `usr.bin/login/Makefile`,
`usr.sbin/bsdinstall/include/Makefile` and
`usr.sbin/bsdconfig/share/common.subr`.

## Building

On FreeBSD:

```sh
distro/build.sh buildworld buildkernel
distro/build.sh -a arm64 buildworld buildkernel
```

On Linux (tested on Ubuntu 24.04), install the toolchain first.  Use clang
21, the LLVM version FreeBSD 15.2 ships: FreeBSD's C++ headers fail to
compile with older versions under its strict warning flags.  Ubuntu 24.04
doesn't package clang 21, so add LLVM's own repository:

```sh
curl -fsSL https://apt.llvm.org/llvm-snapshot.gpg.key \
    -o /etc/apt/trusted.gpg.d/apt.llvm.org.asc
echo 'deb https://apt.llvm.org/noble/ llvm-toolchain-noble-21 main' \
    > /etc/apt/sources.list.d/llvm-21.list
apt-get update
apt-get install clang-21 lld-21 llvm-21 bmake libarchive-dev flex m4 time ccache
distro/build.sh buildworld buildkernel
```

Build output goes to `../obj` next to the source, or to `$OBJDIR`.
A Linux host can build world and kernel, and a test disk image:

```sh
distro/mkimage.sh -c ../images/untitled-amd64.img   # -c: serial console too
distro/mkimage.sh -a arm64 -c ../images/untitled-arm64.img
```

The amd64 image boots from UEFI or BIOS, the arm64 one from UEFI, on
ZFS, with the system services running.  They have no root password:
they are for testing.  In QEMU:

```sh
qemu-system-x86_64 -nodefaults -no-reboot -m 4096 \
    -display none -serial mon:stdio \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd \
    -drive file=../images/untitled-amd64.img,format=raw,if=virtio \
    -netdev user,id=n0 -device e1000,netdev=n0
```

Without KVM, start a new QEMU for every boot: with `-no-reboot`, QEMU
exits when the system restarts instead of resetting it.  QEMU's
software emulator (TCG) keeps the code it translated during one boot
across a reset.  When the next boot keeps writing to memory that held
some of that code, such as a thread's stack, each of those writes takes
a slow path until QEMU happens to flush its cache.  The restart then
crawls for minutes, in the firmware, the loader or the kernel, and most
often looks like a hang after "Trying to mount root".  An empty IDE
CD-ROM makes it worse: its commands time out while the system crawls,
and ata(4) resets and probes it again and again, which stretched the
root mount past half an hour in testing.  `-nodefaults` leaves the
CD-ROM out.  None of this applies with KVM, which doesn't translate
code.

```sh
cp /usr/share/AAVMF/AAVMF_VARS.fd ../images/arm64-vars.fd   # once
qemu-system-aarch64 -M virt -cpu cortex-a72 -no-reboot -m 4096 -nographic \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/AAVMF/AAVMF_CODE.fd \
    -drive if=pflash,format=raw,file=../images/arm64-vars.fd \
    -drive file=../images/untitled-arm64.img,format=raw,if=none,id=d0 \
    -device virtio-blk-pci,drive=d0 \
    -netdev user,id=n0 -device virtio-net-pci,netdev=n0
```

Making install images that contain packages, and building packages with
poudriere, still need a FreeBSD host (see the roadmap).

## Renaming

1. Edit `distro/distro.conf`.
2. Run `distro/brand.sh` (needs `figlet`).
3. Commit the changed files under `distro/` and rebuild.

## Staying current with FreeBSD

`releng/15.2` receives security and errata fixes only.  GitHub forks don't
follow FreeBSD on their own, so fetch from FreeBSD directly:

```sh
git remote add upstream https://github.com/freebsd/freebsd-src  # once
git fetch upstream releng/15.2
git merge upstream/releng/15.2
```

When FreeBSD 15.3 is released, merge its `releng/15.3` branch the same
way, or rebase `distro/main` onto it.

## Roadmap

1. **Base builds and is branded** — world and kernel build from this
   branch; the boot menu, login message, os-release and installer use
   the distribution's name.  *(Done for amd64 and arm64, built on
   Linux.)*
2. **Bootable test image** — amd64 and arm64 disk images that boot in
   QEMU and show the branding.  *(Done: amd64 boots from UEFI and BIOS,
   arm64 from UEFI.)*
3. **FreeBSD build host and CI** — a FreeBSD machine or VM-based CI job
   that builds amd64 and arm64 images on every push, since packaging and
   image steps need FreeBSD.
4. **Services and CLI** — `utd` and `ut` with history, undo, dry runs and
   permission tiers; then network and Wi-Fi, users, updates and encryption.
   *(Written: system, service, snapshot, user, network, wifi, update
   and encryption.  Tested in memory, and on FreeBSD in the test image
   for everything but Wi-Fi, which needs hardware.  Updates were tested
   with real packages: install, restart into the new version, undo, and
   deleting a version.  Home folder encryption was tested with real
   sign-ins at the console: signing in unlocks the folder, signing out
   locks it, and a new password opens it.  Next: recovery keys, and
   encrypting your own home folder at sign-in; see DESIGN.md.)*
5. **Desktop prototype** — a live image that boots straight into a
   graphical session with a global menu bar, a dock and a file manager.
   First step: evaluate existing open-source Qt components built for
   FreeBSD (for example those from the helloSystem project, after checking
   their licences) against building a new shell.
6. **Installer and first run** — a graphical installer and a first-run
   assistant (language, keyboard, user account, network) instead of
   bsdinstall's text screens.
7. **Updates** — our own pkgbase repository for the base system and a
   package repository for desktop components, with one-click updates.
8. **arm64** — images for arm64 VMs and the boards FreeBSD supports well.
   *(The test image boots in QEMU; real hardware is next.)*
