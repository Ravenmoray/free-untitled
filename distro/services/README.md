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
ut watch                             # changes as they happen
```

Every command takes `--json` for structured output.  Exit status: 0
success, 1 failure, 2 usage error, 3 needs approval or `--confirm`,
4 can't undo (changed since, or already undone).

## What's here

| Area | Commands |
|---|---|
| system | `info`, `rename` |
| service | `list`, `status`, `enable`, `disable`, `start`, `stop` |
| snapshot | `list`, `create`, `delete` |
| (built in) | `history`, `undo` |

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
   change left it in, so it never overwrites a newer change.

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
