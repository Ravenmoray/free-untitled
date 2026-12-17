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
```

The image boots from UEFI or BIOS, on ZFS, with the system services
running, and has no root password: it is for testing.  In QEMU:

```sh
qemu-system-x86_64 -m 4096 -nographic \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd \
    -drive file=../images/untitled-amd64.img,format=raw,if=virtio \
    -netdev user,id=n0 -device e1000,netdev=n0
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
   the distribution's name.  *(Done for amd64, built on Linux.)*
2. **Bootable test image** — an amd64 disk image that boots in QEMU and
   shows the branding.  *(Done: boots from UEFI and BIOS.)*
3. **FreeBSD build host and CI** — a FreeBSD machine or VM-based CI job
   that builds amd64 and arm64 images on every push, since packaging and
   image steps need FreeBSD.
4. **Services and CLI** — `utd` and `ut` with history, undo, dry runs and
   permission tiers; then network and Wi-Fi, users, updates and encryption.
   *(Written: system, service, snapshot, user, network, wifi.  Tested
   in memory, and on FreeBSD in the test image for everything but Wi-Fi,
   which needs hardware.  Next: updates and encryption.)*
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
