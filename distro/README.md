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
| `distro/test/` | Boots a test image in QEMU and runs a script of checks in it. |
| `distro/desktop/` | Makes the desktop preview image: KDE Plasma arranged like a Mac. |
| `distro/ci/` | The steps CI runs, for GitHub Actions or any Ubuntu 24.04 machine. |
| `.github/workflows/distro.yml` | Builds and tests both images on every push. |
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
qemu-system-x86_64 -nodefaults -m 4096 -display none -serial mon:stdio \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd \
    -drive file=../images/untitled-amd64.img,format=raw,if=virtio \
    -netdev user,id=n0 -device e1000,netdev=n0
```

`-nodefaults` leaves out QEMU's empty IDE CD-ROM.  Without KVM, probing
it after a restart has stalled the root mount for half an hour and
more in testing, which looks like a hang after "Trying to mount root".

```sh
cp /usr/share/AAVMF/AAVMF_VARS.fd ../images/arm64-vars.fd   # once
qemu-system-aarch64 -M virt -cpu cortex-a72 -m 4096 -nographic \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/AAVMF/AAVMF_CODE.fd \
    -drive if=pflash,format=raw,file=../images/arm64-vars.fd \
    -drive file=../images/untitled-arm64.img,format=raw,if=none,id=d0 \
    -device virtio-blk-pci,drive=d0 \
    -netdev user,id=n0 -device virtio-net-pci,netdev=n0
```

Making install images that contain packages, and building packages with
poudriere, still need a FreeBSD host (see the roadmap).

## Continuous integration

GitHub Actions runs `.github/workflows/distro.yml` for every push to
`distro/main` and every pull request for it, unless only Markdown files
changed:

- **Services** runs `distro/ci/services.sh`: gofmt, go vet for Linux and
  FreeBSD, the tests with the race detector, a build of `ut`, `utd` and
  `ut-home` for both architectures, and checks of the shell scripts and
  manual pages.
- **Image (amd64)** and **Image (arm64)** run `distro/ci/image.sh`,
  which builds world and kernel, makes a test image, boots it in QEMU
  and runs `distro/test/smoke.cmds` in it with `distro/test/vm.py
  --check`.  The test checks that the services run and a change can be
  undone.  It checks that an encrypted home folder opens at sign-in, is
  locked again with the new password after passwd, and gets a new
  password with its recovery key.  It encrypts a home folder at sign-in,
  runs the setup assistant at the console, and checks that no password
  or recovery key gets into a log.

A push keeps its compressed images for two weeks, as `image-amd64` and
`image-arm64` on the run's page; unpack one with `zstd -d --sparse`.  A
compiler cache carries over from one run to the next, so a push that
changes little builds much faster than the first build, which takes
about an hour and three quarters.  When a step fails, the run's summary page
shows its first errors, and the logs are kept as `logs-amd64` or
`logs-arm64`.

The same steps run on any Ubuntu 24.04 machine:

```sh
sudo distro/ci/setup-ubuntu.sh
distro/ci/services.sh
distro/ci/image.sh amd64 ../ci build image test
```

## Desktop preview

`distro/desktop/` turns a test image into one that boots straight into
a desktop: KDE Plasma 6 on X11, arranged to work like a Mac, with a menu
bar along the top that carries the app's menus, a dock along the bottom
with a trash at its end, window buttons on the left, and a double click
to open things.  The colours, wallpaper and placeholder logo are our own.
It's a prototype for trying things out, built from FreeBSD's packages;
the desktop's real design comes later.

```sh
distro/mkimage.sh -c ../images/untitled-amd64.img
distro/desktop/build.sh ../images/untitled-amd64.img ../images/untitled-desktop.img
```

`build.sh` boots the test image in QEMU, installs the packages in
`distro/desktop/packages` from pkg.FreeBSD.org, adds the settings in
`distro/desktop/files/` (the layout is the look-and-feel package's
`layouts/org.kde.plasma.desktop-layout.js`), draws the wallpaper with
`wallpaper.py`, and adds a `demo` account, password `demo`, which the
sign-in screen signs in by itself.  Like the test image, it has no root
password: it's for trying out, not for keeping anything on.  It took
45 minutes under emulation, without KVM.  It needs a
computer that starts from UEFI, as the QEMU command below does: X draws
on the firmware's framebuffer.  To look at it:

```sh
cp /usr/share/OVMF/OVMF_VARS_4M.fd ../images/desktop-vars.fd
qemu-system-x86_64 -accel kvm -cpu host -m 4096 -smp 4 \
    -drive if=pflash,format=raw,readonly=on,file=/usr/share/OVMF/OVMF_CODE_4M.fd \
    -drive if=pflash,format=raw,file=../images/desktop-vars.fd \
    -drive file=../images/untitled-desktop.img,format=raw,if=virtio \
    -device VGA,xres=1440,yres=900 -device qemu-xhci -device usb-tablet \
    -nic user,model=e1000
```

or take screenshots: run `distro/test/vm.py IMAGE LOG --display 1440x900
--memory 6144 --script distro/desktop/look.cmds` from the directory they
should go in.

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
3. **CI, then a FreeBSD build host** — every push builds amd64 and arm64
   images, boots them and tests them.  *(CI done: GitHub Actions on Linux
   runners, since world, kernel and images all build on Linux; both
   images pass.  Building packages and install images with packages
   still needs a FreeBSD host.)*
4. **Services and CLI** — `utd` and `ut` with history, undo, dry runs and
   permission tiers; then network and Wi-Fi, users, updates and encryption.
   *(Written: system, service, snapshot, user, network, wifi, update
   and encryption.  Tested in memory, and on FreeBSD in the test image
   for everything but Wi-Fi, which needs hardware.  Updates were tested
   with real packages: install, restart into the new version, undo, and
   deleting a version.  Home folder encryption was tested with real
   sign-ins at the console: signing in unlocks the folder, signing out
   locks it, a new password opens it, a folder can be encrypted at
   its owner's next sign-in, and a recovery key sets a new password when
   the old one is forgotten.)*
5. **Desktop prototype** — a live image that boots straight into a
   graphical session with a global menu bar, a dock and a file manager.
   First step: evaluate existing open-source Qt components built for
   FreeBSD (for example those from the helloSystem project, after checking
   their licences) against building a new shell.  *(Started: a preview
   image with KDE Plasma 6 arranged like a Mac, from FreeBSD's packages;
   see Desktop preview above.  Tested under emulation, with
   screenshots.)*
6. **Installer and first run** — a graphical installer and a first-run
   assistant (language, keyboard, user account, network) instead of
   bsdinstall's text screens.  *(Started: the first-run assistant runs
   at the console until the computer is set up, asking for the
   keyboard, Wi-Fi, time zone, first account, encryption, name, remote
   sign-in and updates.  The services describe its steps, so the
   desktop's assistant will ask the same questions.  Tested in the test
   image by the smoke test.)*
7. **Updates** — our own pkgbase repository for the base system and a
   package repository for desktop components, with one-click updates.
8. **Security posture** — a part of `utd` that keeps an inventory of
   everything installed, in and outside the base system, matches it
   against security advisories, works out with the agent which bugs can
   be reached here, mitigates them and then patches them, and keeps a
   registry of keys and certificates.  Rotating keys stays
   security-sensitive: the system prepares it and a person confirms.
   See DESIGN.md.  *(Started: crash dumps are off, and only saved
   encrypted; SSH keys live outside home folders, changed only through
   `ut ssh-keys`; a new recovery key is typed back before going on, and
   sign-in asks about one that hasn't been checked; root is locked once
   the computer is set up, and administrators use doas, or sudo.)*
9. **arm64** — images for arm64 VMs and the boards FreeBSD supports well.
   *(The test image boots in QEMU; real hardware is next.)*
