# Design

Draft, from the first design discussion (December 2026).  Decisions are
stated as decisions; anything still open is listed at the end.

## Goals

1. **Familiar.** The first desktop works the way a Mac does: menu bar,
   dock, windows, a central file manager.  Familiarity is the point; a
   new interface design comes later.
2. **Command-first.** Every capability exists as a command.  Every GUI
   action maps one-to-one to a command, and every command that changes
   something has a GUI equivalent.
3. **Headless by default.** A system with no display is complete and
   fully manageable; the desktop is an add-on.
4. **Operable by an AI.** An AI agent will run the system through the
   CLI, so the CLI is designed for programs as much as for people.
5. **Undoable.** System changes can be taken back wherever that is
   technically possible.
6. **Secure without nagging.** The system asks for permission when
   security needs it, and not otherwise.

Target hardware: consumer laptops and desktops, and virtual machines,
on amd64 and arm64.

## Architecture

```
  Desktop (shell, Settings)      CLI      AI agent (drives the CLI)
               \                  |                /
                +------ service API (local socket) ------+
                                  |
       services: network, users, updates, storage, display, ...
                                  |
        FreeBSD: rc.conf, ifconfig, wpa_supplicant, pkg, ZFS, ...
```

- **Only services change the system.** The desktop and the CLI hold no
  logic of their own; they call the service API.  That is what keeps them
  equal.
- **One registry of commands.** Each command is declared once: its name,
  arguments, output, the permission it needs and whether it can be
  undone.  CLI help, GUI bindings, the agent's tool descriptions, the
  documentation and the parity tests are all generated from it.
- **Parity is tested.** CI fails if a command has no GUI binding (unless
  it is marked CLI-only, such as low-level diagnostics) or if a GUI
  control is not bound to a command.

## Commands

Grammar: `<cli> <area> <verb> [object] [options]`, in plain words.

```
ut wifi join "Home"
ut user add alice --admin
ut update install
ut snapshot create "Before trying the beta"
```

(`ut` is a placeholder until the distribution has a name.)

Every command:

- prints readable text by default and a stable, documented structure
  with `--json`;
- supports `--dry-run`, which shows exactly what would change without
  changing it;
- returns a change ID when it changes something;
- fails with a structured error: a code, a message, and a suggested fix.

System-wide commands:

| Command | Purpose |
|---|---|
| `ut help [--json]` | List every command with its arguments, so people and the agent can discover them |
| `ut history` | Changes made, by whom (person, app or agent) and when |
| `ut undo <change>` | Reverse a change |
| `ut watch <area>` | Stream changes as they happen |

## Undo

Three levels, chosen by what a change touches:

1. **Settings** (network, users, services, preferences): a journal records
   each change's before and after state; undo applies the reverse.
2. **System software** (updates, base packages): the update runs in a new
   ZFS boot environment; undo boots the previous one.
3. **Files**: periodic ZFS snapshots, browsable by time.

Some actions cannot be undone.  The registry tells two kinds apart:

- **Destructive** actions lose data, for example erasing a disk,
  deleting a snapshot or deleting a home folder.  They always need
  explicit confirmation, and only a person can do them.
- **Permanent** actions lose nothing but can't sensibly be reversed, for
  example setting a password: undo should never bring back an old
  password.  They need no confirmation, but the agent asks first.

This makes **ZFS the default root file system** for installed systems.

## Permissions

| Tier | Examples | What happens |
|---|---|---|
| Read | status, lists, history | Never asks |
| Own settings | wallpaper, keyboard, own files | Never asks |
| System changes | Wi-Fi for everyone, services, updates | Administrator approval, remembered for a few minutes |
| Security-sensitive | users and admin rights, passwords and keys, firewall, remote access, the agent's own permissions | Administrator approval every time |
| Destructive | erase disk, delete a snapshot or home folder | Confirmation every time, even for administrators; never the agent |

Security-sensitive changes are separate from other system changes
because undoing them does not undo their effect: an SSH port that was
open for an hour may already have let someone in.

The desktop shows a password or fingerprint prompt; the CLI asks on
the terminal.

### The AI agent

- **Acts on its own** for anything that can be undone: own settings and
  system changes alike.  Before a change that touches files, the service
  takes a ZFS snapshot so the change stays undoable.
- **Asks first** for security-sensitive and permanent changes, and
  never approves its own requests.  It can't make destructive changes
  at all: a person has to.
- **Is visible.** It runs under its own identity; every change it makes
  is in `ut history` with its reason, and the desktop shows a
  notification with an Undo button.
- **Can be limited.** Administrators can require approval for specific
  areas, for example `ut agent require-approval network`.

### Where the agent's model runs

The user chooses: a model running on the machine, a cloud model, or both.

- **Pluggable.** The agent reaches the system only through the CLI, so
  its model can be swapped without changing anything else.  Model
  backends are packages; local and cloud backends share one interface.
- **Local works offline** and keeps everything on the machine.  Consumer
  laptops run small models well enough for routine tasks, mostly on the
  CPU, since GPU acceleration for AI is more limited on FreeBSD than on
  Linux.
- **Cloud is opt-in.** Until the user turns it on, nothing the agent
  sees leaves the machine.  When it is on, the user can keep certain
  areas local only, for example files in their home directory.
- **Both:** the local model handles simple tasks and offline use and hands
  harder tasks to the cloud model, within those limits.
- Cloud credentials are stored with the system's other secrets, never in
  plain configuration files.


## Live updates

Services publish an event whenever their state changes.  The desktop and
`ut watch` subscribe to these events, so a change made from the CLI
appears in Settings at once, and vice versa.  Polling is used only where
FreeBSD offers no event source.

## Security posture

Bugs are being found faster than ever, many of them by AI, and much of
what runs on a computer is installed outside the operating system, where
nothing keeps it current.  So one part of `utd` knows everything
installed on the machine, watches for threats to it, and acts on them
within the permission tiers.  Not built yet; the commands below are
proposals.

1. **Inventory.** A live list of everything installed, not only
   packages: the base system, pkg, language packages (pip, npm, cargo,
   Go modules), jails, firmware, and apps in home folders.  Each item
   records where it came from, who installed it and how to update it, so
   the system can keep current what it didn't install.  osquery runs on
   FreeBSD and could seed it.
2. **Threat feeds.** FreeBSD security advisories and errata notices,
   VuXML, OSV.dev (which covers most language ecosystems), NVD, and
   CISA's list of known exploited vulnerabilities, matched against the
   inventory every few hours.  Feeds are downloaded whole and matched on
   the machine, so the inventory never leaves it.
3. **Exposure.** The agent reads each advisory and works out whether the
   bug can be reached here: is the service running, is its port open, is
   the risky feature turned on, does anything load the library?  A bug
   that is exploited and reachable goes first; one in a library nothing
   loads waits for the next update.
4. **Mitigate, then patch.** First, within minutes, make the bug
   unreachable: stop the service, block the port, or tighten the jail.
   Then patch, into a new version for system software, with health
   checks and automatic rollback.  Each step is an ordinary command, in
   `ut history` and under the usual tiers: undoable system changes, such
   as stopping an ordinary service, go ahead without asking, as any
   change the agent makes does; firewall rules and remote access are
   security-sensitive, so they're prepared and a person confirms.
5. **Keys and certificates.** A registry of every secret on the machine:
   SSH host and user keys, TLS certificates, home folder keys, package
   signing keys, API tokens and the agent's cloud credentials.  For each,
   it records where it is and what uses it, its algorithm, age and
   expiry, and how to rotate it, never the secret itself.  ACME renews
   public certificates, a small internal certificate authority (such as
   step-ca) issues them for local services, and weak algorithms, such as
   SHA-1 signatures and short RSA keys, are flagged with a plan to
   replace them, as is key exchange that isn't post-quantum yet.
6. **Daily self-check.** `pkg audit`, listening services and open
   ports, configuration drift from a hardening baseline, keys and
   certificates near expiry, and home folders that aren't encrypted,
   reported in plain words for the person and for the agent to work
   through.

**Rotating keys is cautious.**  It is the one place where acting first
can lock someone out: a new SSH host key breaks every client that knew
the old one, a sign-in key replaced before its new half is everywhere
it's needed shuts its owner out, and a home folder or disk key changed
wrongly loses the files.  So rotating anything used to sign in, any home
folder or disk key, package signing keys, and anything else whose
mistake can't be undone by the system itself is security-sensitive,
whoever asks: the service prepares everything (the new key made, the
old one kept, the steps and the way back written out), and a person
confirms.  Renewing a certificate without changing who trusts it, as
ACME does, goes ahead.

```
ut security status              # the self-check's findings
ut security inventory [--json]  # everything installed, and how it updates
ut security advisories          # matches, with whether each is reachable
ut security keys                # the key and certificate registry
ut security rotate KEY          # security-sensitive: prepare, then confirm
```

## First run

A new computer asks its questions before anyone signs in, as a Mac's
setup assistant does: keyboard, Wi-Fi, time zone, the first account,
encryption, the computer's name, remote sign-in and updates.

- **The steps come from the services, as data.**  `setup steps` gives
  each step's words, the command it runs and the questions that fill
  in its arguments.  The console's assistant (`ut setup`) and the
  desktop's only present them, so the two can't drift apart, and the
  agent or a script can set a computer up with the same commands.
- **The console** runs the assistant in place of the sign-in prompt
  until `setup finish`, which needs an administrator account.
- **The desktop** (next): while the computer isn't set up, the sign-in
  screen starts the graphical assistant in place of the greeter.

## Open questions

- **Names** for the distribution and the CLI.
- **Who approves the desktop's setup assistant.**  It runs before there's
  an account, as the sign-in screen's own user, which may change
  nothing.  Proposal: until `setup finish`, utd lets that user run the
  commands `setup steps` names, and nothing else, as the console's
  assistant runs as root.  A computer someone else can reach before it's
  set up is no worse off than with the console's assistant.
- **Service API transport.** Proposal: JSON over a UNIX socket, described
  by the command registry, with a D-Bus bridge for desktop apps that
  expect D-Bus.
- **Who may change Wi-Fi.** A Mac lets anyone signed in join networks
  and turn Wi-Fi on and off.  Here, for now, it needs an administrator,
  because the services can't yet tell the person at the computer from
  someone logged in remotely.  Revisit once the desktop session exists.
- **Where base system updates come from.** Updates install packages
  only.  The base system is built from this tree, so shipping it as
  updates needs our own pkgbase repository, signing keys and a build
  machine.  Until then a new base means a new image.
- **When updates install.** A Mac downloads updates in the background
  and asks to restart.  Here `update install` runs only when asked.
  Proposal: check daily, install into a new version in the background
  (it changes nothing until a restart), and tell the person; never
  restart for them.  There is also no `ut system restart` yet.
- **Apps versus the system.** Every package update goes into a new
  version and waits for a restart, even an app's.  A Mac updates apps in
  place.  Once desktop apps exist, they may want their own, in-place
  path with its own undo.
- **Old versions pile up.** Each holds the space of everything that
  changed since.  Proposal: keep the running version, the one before it,
  and any the person kept by hand, and offer to remove the rest when
  space runs low.  Removing needs a person, so the agent can only
  suggest it.
- **History across versions.** History is shared by all versions, but
  system settings belong to the version they were made in.  History
  marks a change made in another version, and undoing one is refused if
  the setting differs here, or applied here, with a note saying so, if
  it matches.  Should it be refused outright instead?
- **Recovering an encrypted home folder.** Decided: each person has a
  recovery key of their own, as a Mac's personal FileVault recovery key.
  Each home folder (ZFS native encryption, a file system per home
  folder) has a random key, kept in a key file beside the home folders,
  locked with the password and sealed to the recovery key, which is
  shown once, when the folder is encrypted.  It opens only that folder,
  and an administrator can't open it without it: only its public half is
  kept.  pam_ut_home opens the key at sign-in and hands it to pam_zfs_key,
  and locks it with a new password when the password changes.  An
  institutional key, one per computer held by an administrator, was
  left out: it would let an administrator into everyone's files.  See
  services/README.md.  Still open: the login window should offer the
  recovery key when the password is forgotten, where today it's `ut
  encryption recover` from another account or over SSH; and should the
  recovery key be shown again as a QR code, or printed?
- **Encrypting your own home folder.** Decided: it has to be copied
  while nobody uses it, which on a computer with one account means never
  while its owner is signed in, so `ut encryption on NAME --at-sign-in`
  encrypts it at their next sign-in at the computer, when the password
  is at hand (legacy FileVault encrypted at sign-out the same way).
  Anyone may ask for their own; it's done by a step in the sign-in
  session, and utd tidies up after one that was cut off.  Still open:
  the login window should show progress, where the console only prints
  a line before and after; and a person who only ever signs in over SSH
  waits forever, so should `ut` suggest signing in at the computer?
- **Crash dumps, SSH keys and a lost recovery key.** Decided: a crash
  dump holds kernel memory, unlocked home folders' keys among it, so
  dumps are off (`dumpdev="NO"`), and `ut crash-dumps on` saves them
  only encrypted to a public key whose private key stays on another
  computer.  SSH keys live in `/etc/ssh/keys`, root-owned and changed
  only through `ut ssh-keys`, so a key sign-in works while the home
  folder is locked (the password is then asked for once, to unlock it),
  and nothing running as the person can add a way in.  And since losing
  both the password and the recovery key loses the files, the person
  types the end of a new recovery key back before going on.  Still open:
  backups keyed separately, so that a lost key doesn't mean lost files.
- **Root, sudo, SSH passwords and unchecked keys.** Decided: root is
  locked once the computer is set up, and administrators run commands
  as root with doas and their own password; `sudo` hands sudo's common
  uses to doas, so habits and scripts keep working.  A recovery key
  whose end wasn't typed back right stays unchecked, and sign-in asks
  about it a day later; a checked one, half a year later; `ut encryption
  check-recovery-key` checks it whole.  Signing in over SSH with the
  password unlocks the home folder, as at the computer.  sshd ignores
  `~/.ssh/authorized_keys` unless its owner turns it on, per person,
  knowing that any program of theirs can then add a key.  Still open:
  doas asks for the password every time, as its `persist` needs
  OpenBSD's authentication; remembering it for a few minutes, per
  terminal, would be closer to what people expect of sudo.
- **Encrypted by default.** Should the first-run assistant encrypt the
  first account's home folder, as a Mac turns FileVault on?  Recovery is
  settled now, so it could, showing the recovery key as the last step.
- **Encrypting the whole disk too.** Home folder encryption leaves the
  system, swap and the blocks of deleted unencrypted copies readable.
  GELI under ZFS covers those, but only when installing, with a
  passphrase typed before the system starts.  Offer it as an installer
  option?
- **Mitigating without asking.** Blocking a port only narrows what can
  reach the machine, yet firewall changes are security-sensitive, so a
  mitigation waits for a person, perhaps overnight.  Should the security
  service be allowed to block a port or stop a remote-access service
  unasked when an exploited bug is reachable, and the change can't cut
  off the person's own way in, such as the SSH session they're using?
- **How far the inventory looks.** Apps in home folders belong to their
  owners, and an encrypted home folder can only be read while it's
  unlocked.  Should the inventory read only what each person installed
  through `ut`, or scan home folders too, and who sees the result?
- **Supported hardware list.** Wi-Fi, graphics, sleep and Bluetooth
  support on FreeBSD varies by model, so pick reference laptops early
  and test on them.
