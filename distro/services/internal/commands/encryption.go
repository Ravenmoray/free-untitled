package commands

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// ---- encryption ---------------------------------------------------------
//
// Each person's home folder can be encrypted with their password (ZFS
// native encryption, a file system per home folder): it unlocks when they
// sign in with the password and locks when they sign out.  The whole
// disk, with GELI, is only set up when installing; see DESIGN.md.

// Effect kinds.
const (
	KindHomeEncryption = "home-encryption" // target: account name; "on" or "off"
	KindHomeLock       = "home-lock"       // target: account name; "locked" or "unlocked"
)

// homeEncryptionHandler encrypts home folders.  Encrypting needs the
// person's password, so it can't be the way an undo goes; decrypting
// needs the home folder unlocked, but no secret.
type homeEncryptionHandler struct{ sys system.System }

func (h homeEncryptionHandler) home(name string) (system.User, system.HomeState, bool, error) {
	u, ok, err := findUser(h.sys, name)
	if err != nil || !ok {
		return u, system.HomeState{}, false, err
	}
	st, err := h.sys.HomeState(u)
	return u, st, true, err
}

func (h homeEncryptionHandler) Read(name string) (effect.State, error) {
	_, st, ok, err := h.home(name)
	if err != nil || !ok {
		return effect.Absent, err
	}
	if st.Encrypted {
		return effect.Is("on"), nil
	}
	return effect.Is("off"), nil
}

func (h homeEncryptionHandler) Apply(name string, to effect.State) error {
	u, _, ok, err := h.home(name)
	switch {
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("there is no account %s", name)
	case to.Value == "on":
		return fmt.Errorf("encrypting %s's home folder needs their password", name)
	}
	return refusedMove(h.sys.DecryptHome(u), name, "decrypted")
}

func (h homeEncryptionHandler) ApplySecret(name string, to effect.State, password string) error {
	u, _, ok, err := h.home(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	return wrongPassword(refusedMove(h.sys.EncryptHome(u, password), name, "encrypted"),
		"The home folder is encrypted with the password "+name+" signs in with.")
}

// refusedMove turns the reasons a home folder can't be moved into the
// usage errors the commands give, so an undo refused for one of them
// reads as the command would.
func refusedMove(err error, name, how string) error {
	var si *system.SignedInError
	switch {
	case errors.Is(err, system.ErrHomeLocked):
		return lockedHome(name)
	case errors.As(err, &si):
		return signedIn(name, how)
	}
	return err
}

func lockedHome(name string) error {
	return core.Usage(fmt.Sprintf("Unlock it with %s's password first: %s encryption unlock %s", name, core.CLIName, name),
		"%s's home folder is locked, so its files can't be moved out of encryption.", name)
}

func signedIn(name, how string) error {
	return core.Usage(fmt.Sprintf("Once %s has signed out and their programs have ended, run this from another administrator's account, or as root at the console.", name),
		"%s is signed in or has programs running, so their home folder is in use and can't be %s now.", name, how)
}

// wrongPassword turns a WrongPasswordError into a usage error, so the
// person is told to try again rather than that something broke.
func wrongPassword(err error, fix string) error {
	var wp *system.WrongPasswordError
	if errors.As(err, &wp) {
		return core.Usage(fix, "That isn't %s's password, so nothing was changed.", wp.Name)
	}
	return err
}

func (homeEncryptionHandler) Describe(name string, from, to effect.State) string {
	if to.Value == "on" {
		return "Encrypt " + name + "'s home folder with their password, and delete the unencrypted copy"
	}
	return "Turn off encryption for " + name + "'s home folder, keeping its files"
}

func (homeEncryptionHandler) CanRestore(from, to effect.State) bool { return to.Value == "off" }

// Home folders aren't part of a version of the system.
func (homeEncryptionHandler) SharedByVersions() bool { return true }

// homeLockHandler unlocks and locks encrypted home folders.  Absent
// means the home folder isn't encrypted.
type homeLockHandler struct{ sys system.System }

func (h homeLockHandler) Read(name string) (effect.State, error) {
	_, st, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil || !ok || !st.Encrypted {
		return effect.Absent, err
	}
	if st.Unlocked {
		return effect.Is("unlocked"), nil
	}
	return effect.Is("locked"), nil
}

func (h homeLockHandler) Apply(name string, to effect.State) error {
	u, _, ok, err := homeEncryptionHandler(h).home(name)
	switch {
	case err != nil:
		return err
	case !ok:
		return fmt.Errorf("there is no account %s", name)
	case to.Value != "locked":
		return fmt.Errorf("unlocking %s's home folder needs their password", name)
	}
	return h.sys.LockHome(u)
}

func (h homeLockHandler) ApplySecret(name string, to effect.State, password string) error {
	u, _, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	return wrongPassword(h.sys.UnlockHome(u, password), "It unlocks with the password it was encrypted with.")
}

func (homeLockHandler) Describe(name string, from, to effect.State) string {
	if to.Value == "unlocked" {
		return "Unlock " + name + "'s home folder"
	}
	return "Lock " + name + "'s home folder"
}

func (homeLockHandler) CanRestore(from, to effect.State) bool { return to.Value == "locked" }

func (homeLockHandler) SharedByVersions() bool { return true }

// ---- commands -------------------------------------------------------------

// encryptionStatus is what "encryption status" reports.
type encryptionStatus struct {
	system.Encryption
	Homes []homeStatus `json:"homes"`
}

type homeStatus struct {
	User      string `json:"user"`
	Path      string `json:"path"`
	Encrypted bool   `json:"encrypted"`
	Unlocked  bool   `json:"unlocked"`
	Problem   string `json:"problem,omitempty"`
}

func homeStatuses(sys system.System) ([]homeStatus, error) {
	users, err := sys.Users()
	if err != nil {
		return nil, err
	}
	out := []homeStatus{}
	for _, u := range users {
		if !u.Person() {
			continue
		}
		st, err := sys.HomeState(u)
		if err != nil {
			return nil, err
		}
		out = append(out, homeStatus{User: u.Name, Path: u.Home, Encrypted: st.Encrypted, Unlocked: st.Unlocked, Problem: st.Problem})
	}
	return out, nil
}

func passwordArg(help string) registry.Arg {
	return registry.Arg{Name: "password", Kind: registry.Secret, Required: true, Help: help}
}

// homeTier is the permission a change to someone's home folder needs:
// people may unlock and lock their own; anyone else's is for an
// administrator.
func homeTier(ctx *core.Context, name string) registry.Tier {
	if ctx.Actor.User == name && ctx.Actor.Kind != "agent" {
		return registry.TierOwn
	}
	return registry.TierSecurity
}

func encryptionCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "encryption status",
				Summary: "Show whether the disk, home folders and swap are encrypted",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				e, err := sys.DiskEncryption()
				if err != nil {
					return nil, err
				}
				homes, err := homeStatuses(sys)
				if err != nil {
					return nil, err
				}
				s := encryptionStatus{Encryption: e, Homes: homes}
				return &core.Result{Text: describeEncryption(s), Data: s}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption on",
				Summary: "Encrypt a person's home folder with their password",
				Args: []registry.Arg{
					userArg(),
					passwordArg("the person's password: the home folder opens with it when they sign in"),
				},
				Tier: registry.TierSecurity, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				u, st, err := movableHome(sys, a)
				if err != nil {
					return nil, err
				}
				if st.Encrypted {
					return &core.Plan{Unchanged: fmt.Sprintf("%s's home folder is already encrypted.", name)}, nil
				}
				if len(a.String("password")) < system.MinKeyPassword {
					return nil, core.Usage(fmt.Sprintf("Give %s a longer password first: %s user set-password %s", name, core.CLIName, name),
						"A home folder can only be encrypted with a password of at least %d characters.", system.MinKeyPassword)
				}
				if err := readyToMove(sys, u, "encrypted"); err != nil {
					return nil, err
				}
				intents := deleteHomeSnapshots(st)
				intents = append(intents, core.Intent{Kind: KindHomeEncryption, Target: name, To: effect.Is("on"), Secret: a.String("password")})
				note := fmt.Sprintf("It unlocks when %s signs in with their password, and locks when they sign out. "+
					"If the password is forgotten, the files can't be recovered.", name)
				if st.Dataset == "" {
					// It was a folder in the home folders' file
					// system, whose snapshots hold copies of it.
					snaps, err := sys.Snapshots(st.Parent)
					if err != nil {
						return nil, err
					}
					if len(snaps) > 0 {
						var names []string
						for _, s := range snaps {
							names = append(names, s.Name)
						}
						note += fmt.Sprintf("\nSnapshots made before now still hold an unencrypted copy: %s. Delete them to remove it: %s snapshot delete NAME",
							strings.Join(names, ", "), core.CLIName)
					}
				}
				return &core.Plan{
					Intents:     intents,
					Destructive: len(st.Snapshots) > 0,
					Done:        "Encrypted " + name + "'s home folder",
					Note:        note,
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption off",
				Summary: "Stop encrypting a person's home folder, keeping its files",
				Args:    []registry.Arg{userArg()},
				Tier:    registry.TierSecurity, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				u, st, err := movableHome(sys, a)
				if err != nil {
					return nil, err
				}
				if !st.Encrypted {
					return &core.Plan{Unchanged: fmt.Sprintf("%s's home folder isn't encrypted.", name)}, nil
				}
				if !st.Unlocked {
					return nil, lockedHome(name)
				}
				if err := readyToMove(sys, u, "decrypted"); err != nil {
					return nil, err
				}
				intents := deleteHomeSnapshots(st)
				intents = append(intents, core.Intent{Kind: KindHomeEncryption, Target: name, To: effect.Is("off")})
				return &core.Plan{
					Intents:     intents,
					Destructive: len(st.Snapshots) > 0,
					Done:        "Turned off encryption for " + name + "'s home folder",
					Note:        fmt.Sprintf("To encrypt it again: %s encryption on %s", core.CLIName, name),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption unlock",
				Summary: "Unlock an encrypted home folder with its owner's password",
				Args: []registry.Arg{
					userArg(),
					passwordArg("the password the home folder is encrypted with"),
				},
				Tier: registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				st, err := encryptedHome(sys, name)
				if err != nil {
					return nil, err
				}
				if st.Unlocked {
					return &core.Plan{Unchanged: fmt.Sprintf("%s's home folder is already unlocked.", name)}, nil
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindHomeLock, Target: name, To: effect.Is("unlocked"), Secret: a.String("password")}},
					Tier:    homeTier(ctx, name),
					Done:    "Unlocked " + name + "'s home folder",
					Note:    fmt.Sprintf("It locks again when %s signs out, or with: %s encryption lock %s", name, core.CLIName, name),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption lock",
				Summary: "Lock an encrypted home folder that isn't in use",
				Args:    []registry.Arg{userArg()},
				Tier:    registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				st, err := encryptedHome(sys, name)
				if err != nil {
					return nil, err
				}
				if !st.Unlocked {
					return &core.Plan{Unchanged: fmt.Sprintf("%s's home folder is already locked.", name)}, nil
				}
				u, _ := personAccount(sys, name)
				if in, err := sys.SignedIn(u); err != nil {
					return nil, err
				} else if in {
					return nil, core.Usage("It locks by itself when they sign out.  If a program of theirs is still running after that, end it, then run this again.",
						"%s is signed in or has programs running, so their home folder is in use and can't be locked now.", name)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindHomeLock, Target: name, To: effect.Is("locked")}},
					Tier:    homeTier(ctx, name),
					Done:    "Locked " + name + "'s home folder",
				}, nil
			},
		},
	}
}

// movableHome finds a person's home folder and refuses one encryption
// can't be turned on or off for.
func movableHome(sys system.System, a core.Args) (system.User, system.HomeState, error) {
	name := a.String("name")
	u, err := personAccount(sys, name)
	if err != nil {
		return u, system.HomeState{}, err
	}
	st, err := sys.HomeState(u)
	if err != nil {
		return u, st, err
	}
	if st.Problem != "" {
		return u, st, core.Usage("", "Encryption can't be turned on or off for %s's home folder: %s.", name, st.Problem)
	}
	if exists, _, _, err := sys.Home(u.Home); err != nil {
		return u, st, err
	} else if !exists {
		return u, st, core.Usage("", "%s has no home folder at %s.", name, u.Home)
	}
	return u, st, nil
}

// readyToMove refuses to move a home folder that is in use or won't fit.
func readyToMove(sys system.System, u system.User, how string) error {
	in, err := sys.SignedIn(u)
	if err != nil {
		return err
	}
	if in {
		return signedIn(u.Name, how)
	}
	used, free, err := sys.HomeSpace(u)
	if err != nil {
		return err
	}
	// The files are copied, so both copies exist for a while.
	if need := used + used/10 + 64<<20; free < need {
		return core.Usage("Free up some space first.",
			"There isn't room to copy %s's home folder: it needs about %s, and %s is free.", u.Name, bytesText(need), bytesText(free))
	}
	return nil
}

// deleteHomeSnapshots are the steps that delete a home folder's own
// snapshots before it's moved: they belong to the file system that goes.
func deleteHomeSnapshots(st system.HomeState) []core.Intent {
	var out []core.Intent
	for _, s := range st.Snapshots {
		out = append(out, core.Intent{Kind: KindSnapshot, Target: s, To: effect.Absent})
	}
	return out
}

// encryptedHome returns the state of a home folder that is encrypted.
func encryptedHome(sys system.System, name string) (system.HomeState, error) {
	u, err := personAccount(sys, name)
	if err != nil {
		return system.HomeState{}, err
	}
	st, err := sys.HomeState(u)
	if err != nil {
		return st, err
	}
	if !st.Encrypted {
		return st, core.Usage(fmt.Sprintf("To encrypt it: %s encryption on %s", core.CLIName, name),
			"%s's home folder isn't encrypted.", name)
	}
	return st, nil
}

// bytesText says how big something is, such as "1.5 GB".
func bytesText(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d bytes", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit && exp < 4; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTP"[exp])
}

func describeEncryption(s encryptionStatus) string {
	e := s.Encryption
	var lines []string
	var on, off []string
	for _, d := range e.Devices {
		name := strings.TrimPrefix(d, "/dev/")
		if system.Encrypted(d) {
			on = append(on, strings.TrimSuffix(name, ".eli"))
		} else {
			off = append(off, name)
		}
	}
	switch {
	case len(off) == 0 && len(on) > 0:
		lines = append(lines, fmt.Sprintf("The startup disk is encrypted: GELI protects %s, so it can't be read without its passphrase or key.", strings.Join(on, ", ")))
	case len(on) > 0:
		lines = append(lines, fmt.Sprintf("Only part of the startup disk is encrypted: GELI protects %s, but not %s.", strings.Join(on, ", "), strings.Join(off, ", ")))
	default:
		lines = append(lines, "The startup disk isn't encrypted, so anyone who has the disk can read its files.")
	}

	homePaths := map[string]bool{}
	if len(s.Homes) > 0 {
		lines = append(lines, "Home folders:")
		for _, h := range s.Homes {
			homePaths[h.Path] = true
			state := "not encrypted"
			switch {
			case h.Encrypted && h.Unlocked:
				state = "encrypted, unlocked"
			case h.Encrypted:
				state = "encrypted, locked"
			}
			lines = append(lines, fmt.Sprintf("  %-16s %s", h.User, state))
		}
	}

	var others []string
	for _, d := range e.Datasets {
		where := d.Mountpoint
		if !strings.HasPrefix(where, "/") {
			where = d.Name
		}
		if homePaths[where] {
			continue
		}
		state := "locked"
		if d.Unlocked {
			state = "unlocked"
		}
		others = append(others, fmt.Sprintf("  %-28s %s", where, state))
	}
	if len(others) > 0 {
		lines = append(lines, "Other encrypted folders:")
		lines = append(lines, others...)
	}

	var plain []string
	for _, sw := range e.Swap {
		if !system.Encrypted(sw) {
			plain = append(plain, strings.TrimPrefix(sw, "/dev/"))
		}
	}
	switch {
	case len(e.Swap) == 0:
	case len(plain) == 0:
		lines = append(lines, "Swap is encrypted.")
	default:
		lines = append(lines, fmt.Sprintf("Swap (%s) isn't encrypted, so what memory writes there can be read from the disk.", strings.Join(plain, ", ")))
	}
	return strings.Join(lines, "\n")
}
