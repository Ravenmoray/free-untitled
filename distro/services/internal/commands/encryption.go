package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// ---- encryption ---------------------------------------------------------
//
// Each person's home folder can be encrypted (ZFS native encryption, a
// file system per home folder, with a key of its own): it unlocks when
// they sign in with their password and locks when they sign out.  Its key
// also opens with a recovery key, shown to them once, for when the
// password is forgotten; see system.Homes and homekey.  The whole disk,
// with GELI, is only set up when installing; see DESIGN.md.

// Effect kinds.
const (
	KindHomeEncryption = "home-encryption" // target: account name; "on" or "off"
	KindHomeLock       = "home-lock"       // target: account name; "locked" or "unlocked"
	// target: account name; "requested" while the home folder is to be
	// encrypted when its owner next signs in, else absent
	KindHomeEncryptAtSignIn = "home-encryption-request"
	// target: account name; "set" while an encrypted home folder's key
	// opens with a recovery key, else absent
	KindHomeRecoveryKey = "home-recovery-key"
	// target: account name; when its owner last showed they have the
	// recovery key, as RFC 3339, else absent
	KindHomeRecoveryCheck = "home-recovery-check"
)

// secrets are what a step is given as its one secret, which is never
// recorded, when it needs more than a password: the current password, a
// recovery key, or a new recovery key's public half.
type secrets struct {
	Password       string `json:"password,omitempty"`
	Current        string `json:"current,omitempty"`
	RecoveryKey    string `json:"recovery_key,omitempty"`
	RecoveryPublic []byte `json:"recovery_public,omitempty"`
}

func (s secrets) encode() string {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // strings and bytes always marshal
	}
	return string(b)
}

func decodeSecrets(secret string) (secrets, error) {
	var s secrets
	if err := json.Unmarshal([]byte(secret), &s); err != nil {
		return s, errors.New("the step's secret isn't in the form it should be")
	}
	return s, nil
}

// newRecoveryKey makes a recovery key for a plan, but not for a dry run:
// a recovery key is shown once, when the change that makes it is made.
func newRecoveryKey(ctx *core.Context) (recoveryKey string, public []byte, err error) {
	if ctx.DryRun {
		return "", nil, nil
	}
	return homekey.NewRecoveryKey()
}

// recoveryNote shows a new recovery key to whoever made it, and
// recoveryData gives it to programs.
func recoveryNote(ctx *core.Context, name, recoveryKey string) string {
	if recoveryKey == "" {
		return ""
	}
	if ctx.Actor.User == name {
		return "Your recovery key: " + recoveryKey + "\n" +
			"Write it down and keep it somewhere safe, away from the computer. If you forget your password, it opens your home folder. It isn't shown again."
	}
	return fmt.Sprintf("%s's recovery key: %s\n"+
		"Give it to %s to write down and keep somewhere safe, away from the computer. If the password is forgotten, it opens the home folder. It isn't shown again. "+
		"%s can replace it with one only they have seen: %s encryption new-recovery-key %s",
		name, recoveryKey, name, name, core.CLIName, name)
}

func recoveryData(recoveryKey string) any {
	if recoveryKey == "" {
		return nil
	}
	return map[string]any{"recovery_key": recoveryKey}
}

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

func (h homeEncryptionHandler) ApplySecret(name string, to effect.State, secret string) error {
	s, err := decodeSecrets(secret)
	if err != nil {
		return err
	}
	u, _, ok, err := h.home(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	return wrongPassword(refusedMove(h.sys.EncryptHome(u, s.Password, s.RecoveryPublic), name, "encrypted"),
		"The home folder opens with the password "+name+" signs in with.")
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
		return "Encrypt " + name + "'s home folder, to open with their password or a recovery key, and delete the unencrypted copy"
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
	return wrongPassword(h.sys.UnlockHome(u, password), "It unlocks with the password "+name+" signs in with.")
}

func (homeLockHandler) Describe(name string, from, to effect.State) string {
	if to.Value == "unlocked" {
		return "Unlock " + name + "'s home folder"
	}
	return "Lock " + name + "'s home folder"
}

func (homeLockHandler) CanRestore(from, to effect.State) bool { return to.Value == "locked" }

func (homeLockHandler) SharedByVersions() bool { return true }

// homeRequestHandler keeps requests to encrypt a home folder when its
// owner next signs in, when the password is at hand.  A request that
// has been carried out reads as absent.
type homeRequestHandler struct{ sys system.System }

func (h homeRequestHandler) Read(name string) (effect.State, error) {
	_, st, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil || !ok || !st.EncryptAtSignIn {
		return effect.Absent, err
	}
	return effect.Is("requested"), nil
}

func (h homeRequestHandler) Apply(name string, to effect.State) error {
	u, ok, err := findUser(h.sys, name)
	switch {
	case err != nil:
		return err
	case !ok && to.Present:
		return fmt.Errorf("there is no account %s", name)
	case !ok:
		return nil
	}
	return h.sys.SetEncryptAtSignIn(u, to.Present)
}

func (homeRequestHandler) Describe(name string, from, to effect.State) string {
	if to.Present {
		return "Encrypt " + name + "'s home folder when they next sign in"
	}
	return "Stop waiting to encrypt " + name + "'s home folder at sign-in"
}

func (homeRequestHandler) CanRestore(from, to effect.State) bool { return true }

func (homeRequestHandler) SharedByVersions() bool { return true }

// homeRecoveryKeyHandler replaces recovery keys, which needs the
// password the home folder's key opens with.
type homeRecoveryKeyHandler struct{ sys system.System }

func (h homeRecoveryKeyHandler) Read(name string) (effect.State, error) {
	_, st, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil || !ok || !st.Encrypted || !st.RecoveryKey {
		return effect.Absent, err
	}
	return effect.Is("set"), nil
}

func (h homeRecoveryKeyHandler) Apply(name string, to effect.State) error {
	return fmt.Errorf("making a recovery key for %s's home folder needs their password", name)
}

func (h homeRecoveryKeyHandler) ApplySecret(name string, to effect.State, secret string) error {
	s, err := decodeSecrets(secret)
	if err != nil {
		return err
	}
	u, _, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	return wrongPassword(h.sys.NewRecoveryKey(u, s.Password, s.RecoveryPublic),
		"It's the password "+name+" signs in with.")
}

func (homeRecoveryKeyHandler) Describe(name string, from, to effect.State) string {
	return "Make a new recovery key for " + name + "'s home folder, so the old one stops working"
}

func (homeRecoveryKeyHandler) CanRestore(from, to effect.State) bool { return false }

func (homeRecoveryKeyHandler) SharedByVersions() bool { return true }

type homeRecoveryCheckHandler struct{ sys system.System }

func (h homeRecoveryCheckHandler) Read(name string) (effect.State, error) {
	_, st, ok, err := homeEncryptionHandler(h).home(name)
	if err != nil || !ok || !st.RecoveryKey || st.RecoveryKeyChecked.IsZero() {
		return effect.Absent, err
	}
	return effect.Is(st.RecoveryKeyChecked.UTC().Format(time.RFC3339)), nil
}

func (h homeRecoveryCheckHandler) user(name string, to effect.State) (system.User, time.Time, error) {
	var at time.Time
	if to.Present {
		var err error
		if at, err = time.Parse(time.RFC3339, to.Value); err != nil {
			return system.User{}, at, err
		}
	}
	u, _, ok, err := homeEncryptionHandler(h).home(name)
	if err == nil && !ok {
		err = fmt.Errorf("there is no account %s", name)
	}
	return u, at, err
}

// Apply puts back when the recovery key was last checked, or that it
// wasn't, as undoing a check does.
func (h homeRecoveryCheckHandler) Apply(name string, to effect.State) error {
	u, at, err := h.user(name, to)
	if err != nil {
		return err
	}
	return h.sys.SetRecoveryKeyChecked(u, at)
}

// ApplySecret checks the recovery key, and records when.
func (h homeRecoveryCheckHandler) ApplySecret(name string, to effect.State, secret string) error {
	s, err := decodeSecrets(secret)
	if err != nil {
		return err
	}
	u, at, err := h.user(name, to)
	if err != nil {
		return err
	}
	if at.IsZero() {
		return fmt.Errorf("a check of %s's recovery key needs the time it's made at", name)
	}
	return recoveryRefused(h.sys.CheckRecoveryKey(u, s.RecoveryKey, at), name)
}

func (homeRecoveryCheckHandler) Describe(name string, from, to effect.State) string {
	switch {
	case !to.Present:
		return "Mark " + name + "'s recovery key as not checked"
	case from.Present && to.Value < from.Value:
		return "Put back when " + name + "'s recovery key was checked before"
	}
	return "Check " + name + "'s recovery key, and record that it opens their home folder"
}

func (homeRecoveryCheckHandler) CanRestore(from, to effect.State) bool { return true }

func (homeRecoveryCheckHandler) SharedByVersions() bool { return true }

// recoveryRefused turns what's wrong with a recovery key into the usage
// errors the commands give.
func recoveryRefused(err error, name string) error {
	var fe *homekey.FormatError
	switch {
	case errors.As(err, &fe):
		return badRecoveryKey(fe)
	case errors.Is(err, homekey.ErrWrongRecoveryKey):
		return core.Usage(fmt.Sprintf("Check it and try again. It's the one shown when the home folder was encrypted, or the last one made with '%s encryption new-recovery-key'.", core.CLIName),
			"That isn't the recovery key for %s's home folder, so nothing was changed.", name)
	case errors.Is(err, homekey.ErrNoRecoveryKey):
		return noRecoveryKey(name)
	}
	return err
}

func badRecoveryKey(fe *homekey.FormatError) error {
	return core.Usage("A recovery key is 24 letters and digits, in groups of four, such as 7KQ2-M9XD-4HPA-W1TS-QE8C-B2VN.",
		"That isn't a recovery key: %s.", fe.Reason)
}

func noRecoveryKey(name string) error {
	return core.Usage(fmt.Sprintf("Set a new password with the current one instead: %s user set-password %s --current-password\nThen make a recovery key: %s encryption new-recovery-key %s",
		core.CLIName, name, core.CLIName, name),
		"%s's home folder has no recovery key.", name)
}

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
	// RecoveryKey is true when it's encrypted and also opens with a
	// recovery key.
	RecoveryKey bool `json:"has_recovery_key"`
	// RecoveryKeyChecked is when its owner last showed they have the
	// recovery key: they typed its end back as it was shown, or all of
	// it in with "encryption check-recovery-key".  A key that hasn't
	// been checked may have been written down wrongly.
	RecoveryKeyChecked time.Time `json:"recovery_key_checked,omitzero"`
	// RecoveryKeyCheckDue is true when it's time to ask its owner to
	// check the recovery key: a day after it was made if it hasn't been
	// checked, else half a year after it last was.
	RecoveryKeyCheckDue bool `json:"recovery_key_check_due,omitempty"`
	// AtSignIn is true when it's to be encrypted at its owner's next
	// sign-in.
	AtSignIn bool   `json:"encrypt_at_sign_in,omitempty"`
	Problem  string `json:"problem,omitempty"`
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
		out = append(out, homeStatus{User: u.Name, Path: u.Home, Encrypted: st.Encrypted, Unlocked: st.Unlocked,
			RecoveryKey: st.RecoveryKey, RecoveryKeyChecked: st.RecoveryKeyChecked, RecoveryKeyCheckDue: st.RecoveryKeyCheckDue,
			AtSignIn: st.EncryptAtSignIn, Problem: st.Problem})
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
				Summary: "Encrypt a person's home folder, to open with their password, now or when they next sign in",
				Args: []registry.Arg{
					userArg(),
					{Name: "password", Kind: registry.Secret, Required: true, Unless: "at-sign-in",
						Help: "the person's password: the home folder opens with it when they sign in"},
					{Name: "at-sign-in", Kind: registry.Bool,
						Help: "encrypt it when the person next signs in at the computer, with the password they sign in with; for a home folder in use, such as your own"},
				},
				Tier: registry.TierOwn, Changes: true,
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
				if a.Bool("at-sign-in") {
					return encryptAtSignIn(ctx, sys, a, u, st)
				}
				if err := readyToMove(sys, u, "encrypted",
					fmt.Sprintf("Or encrypt it when they next sign in: %s encryption on %s --at-sign-in", core.CLIName, name)); err != nil {
					return nil, err
				}
				rk, pub, err := newRecoveryKey(ctx)
				if err != nil {
					return nil, err
				}
				intents := deleteHomeSnapshots(st)
				intents = append(intents, core.Intent{Kind: KindHomeEncryption, Target: name, To: effect.Is("on"),
					Secret: secrets{Password: a.String("password"), RecoveryPublic: pub}.encode()})
				note := fmt.Sprintf("It unlocks when %s signs in with their password, and locks when they sign out.", name)
				if rk != "" {
					note += "\n" + recoveryNote(ctx, name, rk)
				}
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
					Tier:        registry.TierSecurity,
					Destructive: len(st.Snapshots) > 0,
					Done:        "Encrypted " + name + "'s home folder",
					Note:        note,
					Data:        recoveryData(rk),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption off",
				Summary: "Stop encrypting a person's home folder, keeping its files, or stop waiting to encrypt it at sign-in",
				Args:    []registry.Arg{userArg()},
				Tier:    registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				// A request to encrypt it at sign-in is cancelled
				// whatever state the home folder is in.
				if u, err := personAccount(sys, name); err != nil {
					return nil, err
				} else if st, err := sys.HomeState(u); err != nil {
					return nil, err
				} else if st.EncryptAtSignIn {
					return &core.Plan{
						Intents: []core.Intent{{Kind: KindHomeEncryptAtSignIn, Target: name, To: effect.Absent}},
						Tier:    homeTier(ctx, name),
						Done:    "Stopped waiting to encrypt " + name + "'s home folder at sign-in",
					}, nil
				}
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
				if err := readyToMove(sys, u, "decrypted", ""); err != nil {
					return nil, err
				}
				intents := deleteHomeSnapshots(st)
				intents = append(intents, core.Intent{Kind: KindHomeEncryption, Target: name, To: effect.Is("off")})
				return &core.Plan{
					Intents:     intents,
					Tier:        registry.TierSecurity,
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
					passwordArg("the password the person signs in with, which the home folder opens with"),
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
		{
			// ut-home runs this as someone signs in at the computer,
			// when their home folder is to be encrypted then.  Its
			// messages are for them.
			Spec: registry.Spec{
				Name:    "encryption sign-in",
				Summary: "Encrypt a home folder as its owner signs in, if they asked for that",
				Args: []registry.Arg{
					userArg(),
					passwordArg("the password the person signed in with"),
				},
				Tier: registry.TierSecurity, Changes: true, Internal: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				u, err := personAccount(sys, name)
				if err != nil {
					return nil, err
				}
				st, err := sys.HomeState(u)
				if err != nil {
					return nil, err
				}
				if st.Encrypted || !st.EncryptAtSignIn {
					return &core.Plan{Unchanged: "Nothing to do."}, nil
				}
				next := "It will be encrypted the next time you sign in."
				cancel := fmt.Sprintf("To stop waiting to encrypt it: %s encryption off %s", core.CLIName, name)
				if st.Problem != "" {
					return nil, core.Usage(cancel, "Your home folder wasn't encrypted, because %s.", st.Problem)
				}
				if exists, _, _, err := sys.Home(u.Home); err != nil {
					return nil, err
				} else if !exists {
					return nil, core.Usage(cancel, "Your home folder wasn't encrypted, because there's nothing at %s.", u.Home)
				}
				if a.String("password") == "" {
					return nil, core.Usage("Choose one with passwd. "+next,
						"Your home folder wasn't encrypted, because you have no password to open it with.")
				}
				if len(st.Snapshots) > 0 {
					return nil, core.Usage(fmt.Sprintf("Delete them with '%s snapshot delete'. %s", core.CLIName, next),
						"Your home folder wasn't encrypted, because its file system has snapshots (%s), which encrypting it would delete.", strings.Join(st.Snapshots, ", "))
				}
				if in, err := sys.SignedIn(u); err != nil {
					return nil, err
				} else if in {
					return nil, core.Usage("It will be encrypted the next time you sign in while you aren't signed in anywhere else.",
						"Your home folder wasn't encrypted, because you're signed in somewhere else or have programs running.")
				}
				if need, free, err := homeRoom(sys, u); err != nil {
					return nil, err
				} else if free < need {
					return nil, core.Usage("Free up some space. "+next,
						"Your home folder wasn't encrypted, because there isn't room to copy it: it needs about %s, and %s is free.", bytesText(need), bytesText(free))
				}
				rk, pub, err := newRecoveryKey(ctx)
				if err != nil {
					return nil, err
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindHomeEncryption, Target: name, To: effect.Is("on"),
						Secret: secrets{Password: a.String("password"), RecoveryPublic: pub}.encode()}},
					Done: "Encrypted " + name + "'s home folder at sign-in",
					Data: recoveryData(rk),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption recover",
				Summary: "Set a new password for a person whose encrypted home folder opens with a recovery key, with that key",
				Args: []registry.Arg{
					userArg(),
					{Name: "recovery-key", Kind: registry.Secret, Required: true,
						Help: "the home folder's recovery key, shown when it was encrypted, such as 7KQ2-M9XD-4HPA-W1TS-QE8C-B2VN"},
					{Name: "password", Kind: registry.Secret, Required: true, Twice: true,
						Help: "the new password, which the home folder opens with from now on"},
				},
				Tier: registry.TierOwn, Changes: true, NotUndoable: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				st, err := encryptedHome(sys, name)
				if err != nil {
					return nil, err
				}
				switch {
				case st.Problem != "":
					return nil, core.Usage("", "%s's home folder can't be recovered: %s.", name, st.Problem)
				case !st.RecoveryKey:
					return nil, noRecoveryKey(name)
				}
				// A dry run isn't given the secrets; see cmd/ut.
				var fe *homekey.FormatError
				if _, err := homekey.RecoveryPublic(a.String("recovery-key")); errors.As(err, &fe) && !ctx.DryRun {
					return nil, badRecoveryKey(fe)
				} else if err != nil && !ctx.DryRun {
					return nil, err
				}
				if err := checkPassword(a.String("password")); err != nil {
					return nil, err
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindPassword, Target: name, To: newPassword,
						Secret: secrets{Password: a.String("password"), RecoveryKey: a.String("recovery-key")}.encode()}},
					Tier: homeTier(ctx, name),
					Done: "Set a new password for " + name + " with the recovery key",
					Note: fmt.Sprintf("%s's home folder opens with the new password now. The recovery key still works; "+
						"as it has been typed in, it's best replaced: %s encryption new-recovery-key %s", name, core.CLIName, name),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption new-recovery-key",
				Summary: "Make a new recovery key for an encrypted home folder, so the old one stops working",
				Args: []registry.Arg{
					userArg(),
					passwordArg("the password the person signs in with, which the home folder opens with"),
				},
				Tier: registry.TierOwn, Changes: true, NotUndoable: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				st, err := encryptedHome(sys, name)
				if err != nil {
					return nil, err
				}
				if st.Problem != "" {
					return nil, core.Usage("", "%s's home folder can't have a new recovery key: %s.", name, st.Problem)
				}
				rk, pub, err := newRecoveryKey(ctx)
				if err != nil {
					return nil, err
				}
				note := recoveryNote(ctx, name, rk)
				if note != "" && st.RecoveryKey {
					note += " The old one no longer works."
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindHomeRecoveryKey, Target: name, To: effect.Is("set"),
						Secret: secrets{Password: a.String("password"), RecoveryPublic: pub}.encode()}},
					Tier: homeTier(ctx, name),
					Done: "Made a new recovery key for " + name + "'s home folder",
					Note: note,
					Data: recoveryData(rk),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "encryption check-recovery-key",
				Summary: "Check that a recovery key, typed in in full, opens a home folder, and record that it does",
				Args: []registry.Arg{
					userArg(),
					{Name: "recovery-key", Kind: registry.Secret, Required: true,
						Help: "the home folder's recovery key, as it was written down, such as 7KQ2-M9XD-4HPA-W1TS-QE8C-B2VN"},
				},
				Tier: registry.TierOwn, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				st, err := encryptedHome(sys, name)
				if err != nil {
					return nil, err
				}
				switch {
				case st.Problem != "":
					return nil, core.Usage("", "%s's recovery key can't be checked: %s.", name, st.Problem)
				case !st.RecoveryKey:
					return nil, core.Usage(fmt.Sprintf("Make one: %s encryption new-recovery-key %s", core.CLIName, name),
						"%s's home folder has no recovery key.", name)
				}
				// A dry run isn't given the secrets; see cmd/ut.
				var fe *homekey.FormatError
				if _, err := homekey.RecoveryPublic(a.String("recovery-key")); errors.As(err, &fe) && !ctx.DryRun {
					return nil, badRecoveryKey(fe)
				} else if err != nil && !ctx.DryRun {
					return nil, err
				}
				now := time.Now().UTC().Truncate(time.Second).Format(time.RFC3339)
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindHomeRecoveryCheck, Target: name, To: effect.Is(now),
						Secret: secrets{RecoveryKey: a.String("recovery-key")}.encode()}},
					Tier: homeTier(ctx, name),
					Done: "Checked " + name + "'s recovery key: it opens their home folder",
					Note: "Keep it somewhere safe, away from the computer.",
				}, nil
			},
		},
	}
}

// encryptAtSignIn plans a request to encrypt a home folder when its owner
// next signs in.  The password isn't needed now: it's the one they sign
// in with.
func encryptAtSignIn(ctx *core.Context, sys system.System, a core.Args, u system.User, st system.HomeState) (*core.Plan, error) {
	name := u.Name
	if a.String("password") != "" {
		return nil, core.Usage("Leave out --password.",
			"--at-sign-in uses the password %s signs in with, so it doesn't take one.", name)
	}
	if st.EncryptAtSignIn {
		return &core.Plan{Unchanged: fmt.Sprintf("%s's home folder is already waiting to be encrypted when they next sign in.", name)}, nil
	}
	if len(st.Snapshots) > 0 {
		return nil, core.Usage(fmt.Sprintf("Delete them first: %s snapshot delete NAME", core.CLIName),
			"%s's home folder has snapshots (%s), which encrypting it would delete.", name, strings.Join(st.Snapshots, ", "))
	}
	if need, free, err := homeRoom(sys, u); err != nil {
		return nil, err
	} else if free < need {
		return nil, core.Usage("Free up some space first.",
			"There isn't room to copy %s's home folder: it needs about %s, and %s is free.", name, bytesText(need), bytesText(free))
	}
	var note string
	if ctx.Actor.User == name {
		note = "It's encrypted when you next sign in at the computer (not over SSH), to open with your password. " +
			"That sign-in takes longer, while the files are copied, and shows you a recovery key to write down: it opens your home folder if you forget your password."
	} else {
		note = fmt.Sprintf("It's encrypted when %s next signs in at the computer (not over SSH), to open with their password. "+
			"That sign-in takes longer, while the files are copied, and shows them a recovery key to write down: it opens the home folder if the password is forgotten.", name)
	}
	note += fmt.Sprintf("\nTo stop waiting to encrypt it: %s encryption off %s", core.CLIName, name)
	return &core.Plan{
		Intents: []core.Intent{{Kind: KindHomeEncryptAtSignIn, Target: name, To: effect.Is("requested")}},
		Tier:    homeTier(ctx, name),
		Done:    "Set " + name + "'s home folder to be encrypted when they next sign in",
		Note:    note,
	}, nil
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
// alt is another way to go about it, for when its owner is signed in.
func readyToMove(sys system.System, u system.User, how, alt string) error {
	in, err := sys.SignedIn(u)
	if err != nil {
		return err
	}
	if in {
		err := signedIn(u.Name, how).(*protocol.Error)
		if alt != "" {
			err.Fix += "\n" + alt
		}
		return err
	}
	need, free, err := homeRoom(sys, u)
	if err != nil {
		return err
	}
	if free < need {
		return core.Usage("Free up some space first.",
			"There isn't room to copy %s's home folder: it needs about %s, and %s is free.", u.Name, bytesText(need), bytesText(free))
	}
	return nil
}

// homeRoom returns how much space moving a home folder needs, and how
// much is free.  The files are copied, so both copies exist for a while.
func homeRoom(sys system.System, u system.User) (need, free int64, err error) {
	used, free, err := sys.HomeSpace(u)
	return used + used/10 + 64<<20, free, err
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
			case h.AtSignIn:
				state = "not encrypted; encrypts when " + h.User + " next signs in"
			case h.Encrypted && h.Unlocked:
				state = "encrypted, unlocked"
			case h.Encrypted:
				state = "encrypted, locked"
			}
			switch {
			case h.Encrypted && !h.RecoveryKey:
				state += "; no recovery key"
			case h.RecoveryKey && h.RecoveryKeyChecked.IsZero():
				state += "; recovery key not checked"
			case h.RecoveryKeyCheckDue:
				state += "; recovery key last checked " + h.RecoveryKeyChecked.Local().Format("2 January 2006")
			}
			lines = append(lines, fmt.Sprintf("  %-16s %s", h.User, state))
			if h.Problem != "" {
				lines = append(lines, fmt.Sprintf("  %-16s %s", "", "Encryption can't be turned on or off: "+h.Problem+"."))
			}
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
