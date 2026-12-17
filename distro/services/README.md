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
| system | `info`, `rename` |
| service | `list`, `status`, `enable`, `disable`, `start`, `stop` |
| snapshot | `list`, `create`, `delete` |
| user | `list`, `show`, `add`, `delete`, `set-password`, `grant-admin`, `revoke-admin`, `set-full-name`, `set-shell` |
| network | `list`, `show`, `use-dhcp`, `set-address`, `set-dns`, `use-automatic-dns` |
| wifi | `status`, `scan`, `known`, `join`, `forget`, `on`, `off` |
| update | `check`, `install`, `versions`, `use`, `remove` |
| encryption | `status` |
| (built in) | `history`, `undo` |

Startup tasks, such as netif, run once when the computer starts and
don't keep running.  `service list` lists them apart, and they can be
enabled and disabled but not started or stopped.  A few scripts, such
as jail, ipfw_netflow and zfskeys, have a status of their own that
always succeeds, so they show as running even when they aren't; they
need areas of their own.

### Accounts

Accounts are changed with pw(8), so the system's own rules apply.  An
administrator is a member of `wheel`, which on FreeBSD is also who may
use su(1).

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

`encryption status` says whether the startup disk is encrypted with
GELI, which datasets ZFS encrypts and whether they're unlocked, and
whether swap is encrypted.  Turning encryption on isn't here yet: how
it should work is an open question in [DESIGN.md](../DESIGN.md).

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
