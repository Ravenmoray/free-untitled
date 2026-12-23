# System services

`utd` is the one program that changes the system on behalf of the
desktop, the `ut` command line and the AI agent, so all three can do
exactly the same things.  `ut` has no commands of its own: it asks `utd`
for the command registry.  See [../DESIGN.md](../DESIGN.md) for the design.

(`ut` and `utd` are placeholder names, like the distribution's.)

## Try it

```sh
ut help                              # every command, grouped by area
ut help --json                       # the same, as data (for the agent)
ut service list
ut service enable ntpd --dry-run     # show what would change
ut service enable ntpd --reason "keep the clock right"
ut history
ut undo 1
ut snapshot create "Before trying the beta"
ut user add ada --full-name "Ada Lovelace" --admin --password
ut wifi join "Home" --password
ut network set-dns 9.9.9.9,149.112.112.112
ut watch                             # changes as they happen
```

Every command takes `--json` for structured output.  Exit status: 0
success, 1 failure, 2 usage error, 3 needs approval or `--confirm`,
4 can't undo (changed since, already undone, or permanent), 5 busy:
another change is in progress, so try again later.

Passwords never go on the command line.  `--password` takes no value:
`ut` asks for the password twice without showing it, or, when standard
input isn't a terminal, reads it as the first line, so scripts can pipe
it in.  It reaches `utd` over its socket and goes straight to pw(8) on
standard input; history keeps only `(hidden)`, and a fingerprint of the
salted hash so undo can tell whether the password changed since.

## What's here

| Area | Commands |
|---|---|
| system | `info`, `rename`, `timezones`, `set-timezone`, `keyboards`, `set-keyboard` |
| service | `list`, `status`, `enable`, `disable`, `start`, `stop` |
| snapshot | `list`, `create`, `delete` |
| user | `list`, `show`, `add`, `delete`, `set-password`, `grant-admin`, `revoke-admin`, `set-full-name`, `set-shell`, `suggest-name` |
| network | `list`, `show`, `use-dhcp`, `set-address`, `set-dns`, `use-automatic-dns` |
| wifi | `status`, `scan`, `known`, `join`, `forget`, `on`, `off` |
| update | `check`, `install`, `versions`, `use`, `remove` |
| encryption | `status`, `on`, `off`, `unlock`, `lock`, `recover`, `new-recovery-key`, `check-recovery-key` |
| setup | `status`, `steps`, `finish`, `restart`; and `ut setup`, the assistant |
| crash-dumps | `status`, `on`, `off` |
| ssh-keys | `list`, `add`, `remove`, `allow-home-file`, `ignore-home-file` |
| (built in) | `history`, `undo` |

Startup tasks, such as netif, run once when the computer starts and
don't keep running.  `service list` lists them apart, and they can be
enabled and disabled but not started or stopped.  A few scripts, such
as jail, ipfw_netflow and zfskeys, have a status of their own that
always succeeds, so they show as running even when they aren't; they
need areas of their own.

### Accounts

Accounts are changed with pw(8), so the system's own rules apply.  An
administrator is a member of `wheel`, who may run commands as root with
doas(1) or sudo.

- **Deleting an account keeps its home folder**, and can be undone: the
  account comes back with the same user ID, groups and password.  pw
  would delete the account's crontab and mail even so, so `utd` sets
  them aside under `/var/db/utd/accounts` first, along with the
  password hash (all readable only by root).
- `--remove-home` also deletes the home folder.  That destroys data, so
  it asks for `--confirm`, can't be undone, and the agent can't do it.
  It only deletes a real folder directly in `/home` whose owner no
  longer has an account.
- Adding an account whose home folder is still there gives it that
  folder's owner as its user ID, so the files are its own again.
- Setting a password can't be undone; restoring an old password is not
  something undo should do.  It needs no `--confirm`, since nothing is
  lost.
- There is always at least one administrator: the last one can't be
  deleted or demoted, not even by undoing the change that made them.
  Root and other system accounts are left to pw(8).
- **Administrators act as root with doas(1)**, and their own password:
  `/etc/doas.conf` lets `wheel` run any command as any user.  `sudo`
  hands sudo's common uses to doas (`sudo CMD`, `-u USER`, `-s`, `-i`,
  `-n`, `-l`, `-v`, `-k`) and explains the rest, such as `-E`; if the
  sudo package is installed, that runs instead.  root itself is locked
  once the computer is set up (see Setup assistant).  doas asks for the
  password each time: its `persist` option works only with OpenBSD's
  authentication, not PAM.  It's in `contrib/doas`, release 6.3p12 of
  the portable doas, with a fix for its output going to standard error
  (`contrib/doas/UNTITLED.md`).
- People can change their own full name and shell.  Everything else is
  security-sensitive.  Changing your own password still goes through
  passwd(1) for now, since it has to check the old one.

### Network and Wi-Fi

Settings live where FreeBSD keeps them, so they survive a restart and
can still be edited by hand: `ifconfig_IF` and `defaultrouter` in
rc.conf, `/etc/resolvconf.conf` for DNS, and `/etc/wpa_supplicant.conf`
for known Wi-Fi networks.

- **Changing an address** stops the interface with its old settings
  (so dhclient stops if it was running), writes the new ones and starts
  it again with `service netif`.  The rest of `ifconfig_IF` (WPA,
  NOAUTO, mtu and so on) is kept.  rc only adds the default route for
  the whole system, so a manual router is set with route(8).  If
  anything fails, the old settings are put back.  Changing the
  connection you're logged in over, by SSH for example, drops you.
- **Manual DNS servers replace the network's**, as on a Mac:
  `name_servers` lists them and `allow_keys` shuts out what DHCP
  provides, including its search domains.
- **Wi-Fi off stays off** after a restart: `NOAUTO` goes into
  `ifconfig_wlan0`.  `wifi on` sets Wi-Fi up the way the installer does
  if it never was.
- **Joining** a network makes it the preferred one (the highest
  priority); wpa_supplicant moves to it when it's in range.  Forgetting
  a network, or giving it a new password, keeps the old password in
  `/var/db/utd/wifi` (root only), so both can be undone.  History holds
  a fingerprint made with a per-machine key instead of the password, so
  it can't be used to guess it.
- Enterprise (WPA-EAP) and WEP networks are listed but left alone: they
  are still set up by hand.
- Network and Wi-Fi changes need administrator approval for now.  A Mac
  lets anyone signed in join Wi-Fi; see the open questions in
  [DESIGN.md](../DESIGN.md).

### Updates

Software updates never change the running system.  `update install`
copies it into a new ZFS boot environment (a *version* of the system,
named after the day, like `update-2026-12-17`), upgrades the packages
there with `pkg -c`, and makes it the one that starts next.  Restarting
starts using it; until then nothing has changed.

- **Undo starts the previous version** from the next restart on.  The
  new version is kept, so redo needs no download, and `update remove`
  deletes it when you no longer want it.  `update use VERSION` picks
  any version by hand.
- **Each version has its own system settings** (`/etc`, `/usr/local`,
  installed packages), as with any boot environment.  Home folders,
  logs, mail and the change history are shared datasets outside the
  boot environments, so history survives going back to an earlier
  version: `/var/db/utd` is its own dataset for that reason, and `utd`
  warns in the system log if it's ever inside the boot environment.
  History marks changes made in another version, such as `(in
  update-2026-12-17)`, and undoing one says which version it changes.
- If anything fails, the half-made version is deleted and the running
  system is untouched.  Only one update waits for a restart at a time.
- **Removing a version destroys it**, so it needs `--confirm`, can't be
  undone, and the agent can't do it.  The running version and the one
  starting next can't be removed.  The agent may install updates and
  undo them without asking, since nothing is lost either way.
- pkg must be set up first (`pkg bootstrap`); until then `update check`
  says how.  Updates cover packages only for now: the base system
  itself comes from this source tree, not from pkgbase.

### Encryption

Each person's home folder can be encrypted, to open with their password.
It becomes a ZFS file system of its own (zroot/home/ada for /home/ada),
encrypted with ZFS native encryption and a random key of its own.  That
key is kept in a key file, `/home/.keys/ada`, readable by root only,
locked twice: with the person's password, and with a recovery key, which
is shown once, to write down, and opens the home folder if the password
is forgotten.  Wherever one is shown to someone at a terminal (`ut`,
`ut setup` and sign-in), they type its last two groups back to show
they've written it down; after a wrong answer it's shown again, and
after three they're told how to make a new one, and it goes on.  A
script or the agent gets it in `--json`'s data, and isn't asked.  A key
typed back right is recorded as checked; one that isn't stays
unchecked, and is asked about sooner (see `check-recovery-key` below).
When they sign in with the password, pam_ut_home(8) opens
the key and pam_zfs_key unlocks the home folder with it; it locks again
when they sign out.  See `/etc/pam.d/system`.

- `encryption on NAME` asks for NAME's password, copies the home folder
  into a new encrypted file system, puts it in place, deletes the
  unencrypted copy and locks it, and shows the recovery key.  NAME must
  be signed out, because a home folder in use can't be moved: run it
  from another administrator's account, or as root at the console, and
  give NAME the recovery key, or have them make a new one only they see.
  It's security-sensitive.  Undoing it moves the files back out, which
  needs the home folder unlocked.
- `encryption on NAME --at-sign-in` encrypts it when NAME next signs in
  at the computer instead, when the password is at hand and the folder
  isn't in use yet, and shows them their recovery key then.  It doesn't
  take a password, so people can ask for their own, and the agent can't;
  anyone else's needs an administrator.  Sign-in says what's happening,
  and if it can't be done yet, such as when NAME is signed in somewhere
  else or has programs running, why; it's tried again at the next
  sign-in.  The request is kept in `/var/db/utd/encrypt-at-sign-in`,
  shared by every version of the system, and goes with the account if
  it's deleted.
- `encryption off NAME` does the reverse for an unlocked home folder,
  and deletes the key file.  It can't be undone, because encrypting needs
  the password; run `encryption on` again instead.  For a home folder
  waiting to be encrypted at sign-in, it stops waiting, which can be
  undone.
- `encryption unlock NAME` and `encryption lock NAME` are for sign-ins
  that don't use the password, such as SSH with a key, which leave the
  home folder locked, and say so.  People unlock and lock their own;
  anyone else's needs an administrator.  After such a sign-in,
  pam_ut_home sets `UT_HOME_LOCKED`, and `/etc/profile.d/ut-home.sh` asks
  for the password once and unlocks it, in shells that read
  `/etc/profile`, such as sh, the default; Control-C goes on without.
  It locks again when the last session ends.
- **Signing in over SSH with the password unlocks it**, as at the
  computer.  sshd asks for the password with keyboard-interactive
  authentication, which runs PAM's authentication and account steps in a
  process of their own, so the key pam_ut_home opens never reaches the
  session.  With its `unlock` option, in `/etc/pam.d/sshd`, it keeps the
  key until the account step, last in that chain once the account is let
  in, and has its helper unlock the home folder then; pam_zfs_key still
  counts the session and locks the home folder when the last one ends.
- `encryption recover NAME` asks for the recovery key and a new
  password, and sets it: the key file opens with it from then on, and so
  does the account.  The recovery key keeps working.  It's typed as
  shown, `7KQ2-M9XD-4HPA-W1TS-QE8C-B2VN`, but case, dashes and spaces
  don't matter, and O, I and L are read as 0, 1 and 1.  People may
  recover their own, if they can still run commands, such as over SSH
  with a key; anyone else's needs an administrator, at whose account the
  person types it.  The agent can do neither.
- `encryption new-recovery-key NAME` asks for NAME's password and shows a
  new recovery key; the old one stops working.  It's how someone whose
  home folder an administrator encrypted gets one only they have seen,
  and how to replace one that has been used.
- `encryption check-recovery-key NAME` asks for the whole recovery key,
  says whether it opens the home folder, and records when it did.  A key
  that hasn't been checked, because its end wasn't typed back right or a
  script made it, may have been written down wrongly: a day after it was
  made, sign-in says so and how to check it or make another, at each
  sign-in until one of those is done.  A checked key is asked about
  again half a year later, in case it's been lost.  `encryption status`
  shows which keys haven't been checked (`recovery_key_checked` and
  `recovery_key_check_due` in `--json`), for the agent's own check-ins.
  People check their own, administrators anyone's; the agent never
  handles a recovery key.  Undoing a check marks the key unchecked
  again.
- A new password locks the key with it too, which needs the current
  password: `user set-password NAME --current-password` asks for both,
  and `passwd` asks for it anyway.  Neither changes the recovery key.
  `passwd` refuses a change if the current password doesn't open the
  key, and root's `passwd NAME`, which doesn't ask for it, for anyone
  whose home folder is encrypted.
- `encryption status` and `user show` say whether a home folder has a
  recovery key.  `encryption status` also says whether the startup disk
  is encrypted with GELI, which other datasets ZFS encrypts, and whether
  swap is encrypted.

What it doesn't protect:

- If both the password and the recovery key are lost, the files can't
  be recovered.  Nobody else, root included, can open a locked home
  folder: the recovery key is each person's own, and only its public
  half is kept, so a new password can be set without it but only it
  opens the key.
- The key file is only as strong as the password: someone with a copy
  of the disk can try passwords against it, though 600,000 rounds of
  PBKDF2 make each guess slow.  Snapshots of /home keep old key files,
  which open with the passwords of their time.
- Snapshots of /home made while the home folder was a plain folder still
  hold an unencrypted copy; `encryption on` lists them.  A home folder's
  own snapshots belong to the file system that's replaced, so moving one
  that has them deletes them, and needs `--confirm`.
- The deleted unencrypted copy's blocks stay on the disk until they're
  reused.  Only encrypting the whole disk when installing covers that.
- Home folders and their key files are shared by every version of the
  system, but passwords aren't: starting a version from before a
  password change leaves the home folder locked at sign-in, and says so;
  `encryption unlock` with the newer password opens it.
- A program still running from the home folder after its owner signs
  out keeps it open, so it stays unlocked; `encryption lock` says it's
  in use until the program ends.
- Only signing in at the computer encrypts a home folder that's waiting
  for it.  Signing in over SSH doesn't: the session starts after the
  person's own programs do, and with a key there's no password.  Nor
  does `su`, which doesn't start a session.

How the pieces fit.  The key file (`internal/homekey`) holds the folder
key twice, each sealed with AES-256-GCM and bound to the account name:
once with a key derived from the password with PBKDF2-SHA256, once with
one agreed between an X25519 key made for the purpose and the recovery
key's public half, through HKDF.  The recovery key is 120 random bits;
its X25519 private key is derived from them.  ZFS takes the folder key,
in hexadecimal, as the file system's passphrase.

pam_ut_home(8) has `/usr/local/libexec/ut-home` do the work, which needs
utd only to encrypt.  At authentication, `ut-home key` opens the key
with the password pam_unix was given, and pam_ut_home puts the key in
the password's place for pam_zfs_key after it.  When the password
changes, after pam_unix, `ut-home key` first makes sure the current
password opens the key, and `ut-home rekey` then locks it with the new
one; pam_zfs_key's own password step, which would change the file
system's key to the password, is gone from the policies.

Encrypting at sign-in works like this.  OpenPAM forgets the password
once authentication is over, so pam_ut_home keeps a copy at
authentication for a person whose home folder is waiting to be
encrypted, and nobody else.  As the session starts, it runs `ut-home
sign-in` with it, which passes it to utd with `encryption sign-in`, a
command the system runs itself: it isn't listed, and only root may run
it.  It shows the recovery key, and pam_ut_home waits for Return.  Then
pam_ut_home opens the new key for pam_zfs_key, which unlocks the newly
encrypted home folder, and login goes into it.

A move into or out of encryption copies the home folder to a new file
system, sets the old one aside, renames the new one into place and
deletes the old one.  The key file is written before an encrypted copy
is made, and deleted once a decrypted one is in place.  If the computer
stops part way, the old one is still there under another name, and
`encryption status` says so; utd tidies up when it starts.  If the new
one isn't in place yet, the old one goes back and the unfinished copy is
deleted; otherwise the old one is deleted, as the move would have.  If
something else has appeared at the home folder's path since, utd leaves
both alone, and says so.

Besides pam_ut_home, two changes in this tree make it work.
pam_zfs_key leaves home folders that aren't encrypted alone: upstream's
unmounts any file system named after the account when its last session
ends, and then can't mount it again.  login(1) goes into the home folder
only once the session has started.  Upstream's goes in first, which keeps the folder busy while
sign-in encrypts it; and when pam_zfs_key mounts the folder, mounting
moves anything inside the mount point onto the new file system, login
included, so the folder stayed busy at sign-out and wasn't locked.  A
`.hushlogin` in an encrypted home folder can't be seen before it's
unlocked, so it doesn't quiet sign-in.

**Crash dumps are off.**  ZFS keeps an unlocked home folder's key in
kernel memory, and a crash dump saves kernel memory, so the images set
`dumpdev="NO"`.  To find out why a computer crashes, `crash-dumps on
PUBLIC-KEY` saves dumps encrypted to an RSA public key, made on another
computer that keeps the private key (dumpon(8) `-k`); `crash-dumps
off`, or undo, stops them again.  It never turns on unencrypted dumps,
and it's security-sensitive, so the agent asks first.  A dump goes to
the swap partition, so a computer without one can't save them, and the
command says so and changes nothing.

### SSH keys

sshd reads each person's keys from `/etc/ssh/keys/NAME`, which root
owns and everyone may read (sshd reads it as the person signing in),
not from `~/.ssh/authorized_keys`, unless they turn that on.  Outside
the home folder, a key signs in while an encrypted home folder is
locked; and since only root can change the file, a program running as
someone, the agent included, can't add a way in behind their back.

- `ssh-keys list NAME` shows NAME's keys: fingerprint, type and comment.
- `ssh-keys add NAME FILE` adds the keys in a `.pub` or authorized_keys
  file, read as the person running `ut`.  People add their own; anyone
  else's, and the agent, need an administrator.  It takes Ed25519,
  ECDSA, security keys (`sk-`) and RSA of 2048 bits or more, without
  options such as `command=`, and refuses a private key without sending
  it anywhere.  `ssh-copy-id` writes `~/.ssh/authorized_keys`, which
  isn't read: use this instead.
- `ssh-keys remove NAME KEY` removes a key by fingerprint or comment.
- `ssh-keys allow-home-file NAME` has sshd also read
  `~NAME/.ssh/authorized_keys`, as tools such as `ssh-copy-id` expect;
  `ssh-keys ignore-home-file NAME` stops it, as by default.  It links
  that file from `/etc/ssh/home-keys/NAME`, sshd's second
  `AuthorizedKeysFile`, which sshd opens as the person and checks as it
  would `~/.ssh/authorized_keys`.  Any program running as them can then
  add a key, and so a way in, without asking, and the file can only be
  read while the home folder is unlocked; the command says so.  People
  turn it on for themselves; anyone else's, and the agent, need an
  administrator.  `ssh-keys list` says when it's on.

Each can be undone, and deleting an account deletes its keys and its
home file link, which undoing that brings back.

### Setup assistant

A new computer asks a few questions before anyone signs in: keyboard,
Wi-Fi (when there is Wi-Fi hardware), time zone, the first account,
encrypting its home folder, the computer's name, remote sign-in and
updates.  `ut setup` asks them at the console, and the desktop's
assistant will ask the same ones.

- **The steps are data, from the services.**  `setup steps` lists each
  step's title, explanation, the command it runs and the questions that
  fill in its arguments, with defaults from the computer as it is.  The
  assistant only asks and runs; it knows no steps itself.  So the
  console, the desktop and the AI agent ask the same questions and make
  the same changes, which are ordinary commands: each one is in the
  history and can be undone.
- **The console runs it until the computer is set up.**  getty runs
  `ut-console` in place of login(1) on the console (the `ut.Pc` and
  `ut.3wire` entries in gettytab).  Until `setup finish` has run, it
  starts the assistant, as root; after that, the usual sign-in prompt.
  If the services aren't running it shows the sign-in prompt, so the
  console is never left unusable.
- **Finishing needs an administrator**, so someone can sign in and
  change settings.  `setup restart` brings the assistant back.
- **Finishing locks root**, once an administrator has a password to
  run commands as root with doas or sudo; if none has, it says so and
  leaves root alone.  Undoing it brings root's password back, except an
  empty one, which undo doesn't restore, so then it can't be undone.
- **Answers carry from step to step in memory only.**  The encryption
  step uses the password the account step asked for, so it isn't typed
  again, and it's never written down anywhere.
- **Test images start set up**, since tests sign in as root;
  `mkimage.sh -c` marks them so, without `setup finish`, so root isn't
  locked.  The smoke test runs the assistant at the console after `ut
  setup restart`, checks that root is locked, and gives it its empty
  password back with doas.

## How a change works

1. A command returns a **plan**: the targets it wants changed and the
   state it wants them in, such as `ntpd_enable="YES"` in rc.conf.
2. The engine reads each target's current state, drops what is already
   right, and checks the caller's **permission tier**.  With `--dry-run`
   it stops here and shows the plan.
3. It applies the steps in order.  If one fails, the earlier ones are
   taken back, so a change happens completely or not at all.
4. It records the change, with each target's state before and after,
   in the journal (`/var/db/utd/journal.jsonl`) and notifies watchers.
5. `undo` sets each target back, but only if it is still in the state the
   change left it in, so it never overwrites a newer change, and only if
   every step can be reversed faithfully: a deleted snapshot can't be
   brought back, so undo refuses rather than make an empty one.
6. Every change, undo included, passes the **guards**: checks on the
   change as a whole that keep the system usable, such as keeping an
   administrator.  Commands check the same things in their own words;
   guards catch what undo would otherwise get past.

Changes are made one at a time.  One that would have to wait more than
a couple of seconds, behind an update for example, isn't made: it fails
as busy and says which change is in progress.  Reading never waits.
When `utd` stops, it finishes the change in progress first.

Two flags in the registry say what can't be undone.  **Not undoable**
changes, such as setting a password, lose nothing, so they run without
`--confirm`; the agent needs approval for them.  **Destructive**
changes, such as deleting a snapshot or a home folder, destroy data:
they ask for `--confirm` every time, and only a person can make them.

Secrets reach the command that needs them but are cleared before
anything is recorded, and must be a change's last step, so taking back
a failed change never needs one.

## Developing

```sh
go test ./...                     # runs on Linux or FreeBSD
go run ./cmd/utd -fake -socket /tmp/utd.sock -journal /tmp/journal.jsonl &
UT_SOCKET=/tmp/utd.sock go run ./cmd/ut help
./build.sh -a amd64 out/          # FreeBSD binaries, from any host
```

`-fake` runs against an in-memory system, so nothing on the host
changes.  `distro/mkimage.sh` builds the services into test images and
enables them at boot.

To add a command, declare it in `internal/commands` with its arguments
and permission tier, and return a plan; history, undo, dry runs, help
and permission checks come with it.
