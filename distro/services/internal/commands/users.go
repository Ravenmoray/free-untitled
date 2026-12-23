package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Effect kinds for accounts.
const (
	KindUser     = "user"     // an account; its value is userAttrs as JSON
	KindMember   = "member"   // "group:user": whether a user is in a group
	KindPassword = "password" // how an account signs in; see System.Password
	KindHome     = "home"     // whether a home folder exists
)

// newPassword is the state a password effect asks for before the new
// password is hashed.  The engine records the real result afterwards.
var newPassword = effect.Is("new")

// userAttrs is what a user effect records about an account.  The account's
// password and groups are separate effects.
type userAttrs struct {
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	FullName string `json:"full_name"`
	Home     string `json:"home"`
	Shell    string `json:"shell"`
}

func attrsOf(u system.User) userAttrs {
	return userAttrs{UID: u.UID, GID: u.GID, FullName: u.FullName, Home: u.Home, Shell: u.Shell}
}

func (a userAttrs) state() effect.State {
	b, _ := json.Marshal(a)
	return effect.Is(string(b))
}

func parseAttrs(s effect.State) (userAttrs, error) {
	var a userAttrs
	err := json.Unmarshal([]byte(s.Value), &a)
	return a, err
}

func findUser(sys system.System, name string) (system.User, bool, error) {
	users, err := sys.Users()
	if err != nil {
		return system.User{}, false, err
	}
	for _, u := range users {
		if u.Name == name {
			return u, true, nil
		}
	}
	return system.User{}, false, nil
}

type userHandler struct{ sys system.System }

func (h userHandler) Read(name string) (effect.State, error) {
	u, ok, err := findUser(h.sys, name)
	if err != nil || !ok {
		return effect.Absent, err
	}
	return attrsOf(u).state(), nil
}

func (h userHandler) Apply(name string, to effect.State) error {
	if !to.Present {
		return h.sys.RemoveUser(name)
	}
	a, err := parseAttrs(to)
	if err != nil {
		return err
	}
	u := system.User{Name: name, UID: a.UID, GID: a.GID, FullName: a.FullName, Home: a.Home, Shell: a.Shell}
	old, ok, err := findUser(h.sys, name)
	if err != nil {
		return err
	}
	if !ok {
		return h.sys.AddUser(u)
	}
	if old.UID != u.UID || old.GID != u.GID || old.Home != u.Home {
		return fmt.Errorf("can't change the user ID, group or home folder of %s", name)
	}
	return h.sys.UpdateUser(u)
}

func (userHandler) Describe(name string, from, to effect.State) string {
	before, _ := parseAttrs(from)
	after, _ := parseAttrs(to)
	switch {
	case !to.Present:
		return fmt.Sprintf("Delete the account %s, keeping its home folder %s", name, before.Home)
	case !from.Present:
		return fmt.Sprintf("Create the account %s (%s) with user ID %d and home folder %s",
			name, after.FullName, after.UID, after.Home)
	}
	var parts []string
	if before.FullName != after.FullName {
		parts = append(parts, fmt.Sprintf("full name from %q to %q", before.FullName, after.FullName))
	}
	if before.Shell != after.Shell {
		parts = append(parts, fmt.Sprintf("shell from %s to %s", before.Shell, after.Shell))
	}
	return fmt.Sprintf("Change %s's %s", name, strings.Join(parts, " and "))
}

// Accounts can always be put back: deleting one keeps its home folder,
// and its password and groups are effects of their own.
func (userHandler) CanRestore(from, to effect.State) bool { return true }

type memberHandler struct{ sys system.System }

func memberTarget(group, user string) string { return group + ":" + user }

func (h memberHandler) Read(target string) (effect.State, error) {
	group, user, _ := strings.Cut(target, ":")
	members, err := h.sys.GroupMembers(group)
	if err != nil || !slices.Contains(members, user) {
		return effect.Absent, err
	}
	return effect.Is(""), nil
}

func (h memberHandler) Apply(target string, to effect.State) error {
	group, user, _ := strings.Cut(target, ":")
	if to.Present {
		return h.sys.AddToGroup(group, user)
	}
	return h.sys.RemoveFromGroup(group, user)
}

func (memberHandler) Describe(target string, from, to effect.State) string {
	group, user, _ := strings.Cut(target, ":")
	switch {
	case group == system.AdminGroup && to.Present:
		return "Make " + user + " an administrator"
	case group == system.AdminGroup:
		return "Take away " + user + "'s administrator rights"
	case to.Present:
		return fmt.Sprintf("Add %s to the group %s", user, group)
	}
	return fmt.Sprintf("Remove %s from the group %s", user, group)
}

func (memberHandler) CanRestore(from, to effect.State) bool { return true }

// passwordHandler's states are those of System.Password: absent when
// there's no account, "locked", "none", or a fingerprint.
type passwordHandler struct{ sys system.System }

func (h passwordHandler) Read(name string) (effect.State, error) {
	pw, err := h.sys.Password(name)
	if err != nil || pw == "" {
		return effect.Absent, err
	}
	return effect.Is(pw), nil
}

func (h passwordHandler) Apply(name string, to effect.State) error {
	switch {
	case !to.Present:
		// The account is about to go: keep its password so the
		// account can be restored with it.
		pw, err := h.sys.Password(name)
		if err != nil || pw == "" {
			return err
		}
		return h.sys.LockPassword(name)
	case to.Value == "locked":
		return h.sys.LockPassword(name)
	case strings.HasPrefix(to.Value, "fp:"):
		return h.sys.RestorePassword(name, to.Value)
	}
	return fmt.Errorf("can't set %s's password without the password itself", name)
}

// ApplySecret sets a new password, which an encrypted home folder's key
// is locked with too: it's opened with the current password, or with the
// recovery key, which recovers the home folder.
func (h passwordHandler) ApplySecret(name string, to effect.State, secret string) error {
	s, err := decodeSecrets(secret)
	if err != nil {
		return err
	}
	if s.RecoveryKey != "" {
		u, ok, err := findUser(h.sys, name)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("there is no account %s", name)
		}
		return recoveryRefused(h.sys.RecoverHome(u, s.RecoveryKey, s.Password), name)
	}
	err = h.sys.SetPassword(name, s.Password, s.Current)
	if errors.Is(err, system.ErrCurrentPasswordNeeded) {
		return currentPasswordNeeded(name)
	}
	return wrongPassword(err, fmt.Sprintf("The current password is the one %s signs in with now. If it's forgotten: %s encryption recover %s", name, core.CLIName, name))
}

func (passwordHandler) Describe(name string, from, to effect.State) string {
	switch {
	case !to.Present:
		return "Set aside " + name + "'s password, so the account can be restored with it"
	case to.Value == "locked":
		return "Lock " + name + "'s password"
	case strings.HasPrefix(to.Value, "fp:") && (!from.Present || from.Value == "locked"):
		return "Restore " + name + "'s previous password"
	}
	return "Set a new password for " + name
}

// A password can be set aside and restored, but an empty or brand-new
// one can't be brought back.
func (passwordHandler) CanRestore(from, to effect.State) bool {
	return !to.Present || to.Value == "locked" || strings.HasPrefix(to.Value, "fp:")
}

type homeHandler struct{ sys system.System }

func (h homeHandler) Read(path string) (effect.State, error) {
	exists, _, _, err := h.sys.Home(path)
	if err != nil || !exists {
		return effect.Absent, err
	}
	return effect.Is(""), nil
}

func (h homeHandler) Apply(path string, to effect.State) error {
	if to.Present {
		return fmt.Errorf("a deleted home folder can't be brought back")
	}
	return h.sys.RemoveHome(path)
}

func (homeHandler) Describe(path string, from, to effect.State) string {
	return "Delete the home folder " + path + " and everything in it"
}

func (homeHandler) CanRestore(from, to effect.State) bool { return !to.Present }

func (homeHandler) Destroys(from, to effect.State) bool { return from.Present && !to.Present }

// ---- commands -------------------------------------------------------------

// Account names follow the usual rules: lower case, starting with a
// letter or underscore, at most 32 characters.
var userNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

const defaultShell = "/bin/sh"

func userArg() registry.Arg {
	return registry.Arg{Name: "name", Kind: registry.String, Required: true, Positional: true,
		Help: "the account name, such as ada"}
}

// personAccount finds a person's account, refusing system accounts such
// as root, which are left to pw(8).
func personAccount(sys system.System, name string) (system.User, error) {
	u, ok, err := findUser(sys, name)
	if err != nil {
		return u, err
	}
	if !ok {
		return u, core.NotFound("There is no account called %q. Run '%s user list' to see them.", name, core.CLIName)
	}
	if !u.Person() {
		return u, core.Usage("System accounts are managed with pw(8).",
			"%s is a system account, not a person's.", name)
	}
	return u, nil
}

// admins lists the people who are administrators.
func admins(sys system.System) ([]string, error) {
	members, err := sys.GroupMembers(system.AdminGroup)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, m := range members {
		if u, ok, err := findUser(sys, m); err != nil {
			return nil, err
		} else if ok && u.Person() {
			out = append(out, m)
		}
	}
	return out, nil
}

// keepAnAdmin refuses to leave the system without an administrator:
// only administrators can run commands as root, with doas(1).
func keepAnAdmin(sys system.System, name, action string) error {
	list, err := admins(sys)
	if err != nil {
		return err
	}
	if slices.Equal(list, []string{name}) {
		return core.Usage(fmt.Sprintf("Make someone else an administrator first: %s user grant-admin NAME", core.CLIName),
			"%s is the only administrator, so you can't %s.", name, action)
	}
	return nil
}

// keepAdmins is keepAnAdmin for every change, undo included.  The
// commands check first and say so in their own words; this catches what
// they can't see, such as undoing the change that made someone an
// administrator after everyone else lost the right.  Like keepAnAdmin,
// it lets a system that has no administrator yet stay that way.
func keepAdmins(sys system.System) core.Guard {
	return func(effects []effect.Effect) error {
		var removed []string
		added := false
		for _, ef := range effects {
			switch ef.Kind {
			case KindMember:
				group, user, _ := strings.Cut(ef.Target, ":")
				if group != system.AdminGroup {
					continue
				}
				if ef.After.Present {
					added = true
				} else {
					removed = append(removed, user)
				}
			case KindUser:
				if !ef.After.Present {
					removed = append(removed, ef.Target)
				}
			}
		}
		if len(removed) == 0 || added {
			return nil
		}
		list, err := admins(sys)
		if err != nil || len(list) == 0 {
			return err
		}
		left := slices.DeleteFunc(slices.Clone(list), func(n string) bool { return slices.Contains(removed, n) })
		if len(left) > 0 {
			return nil
		}
		why := list[0] + " is the only one"
		if len(list) > 1 {
			why = "it takes away all of them (" + strings.Join(list, ", ") + ")"
		}
		return core.Usage(fmt.Sprintf("Make someone else an administrator first: %s user grant-admin NAME", core.CLIName),
			"This would leave no administrator: %s.", why)
	}
}

// passwordOpensHome checks that a new password can be set for an account
// whose home folder may be encrypted: its key opens with the current
// password, which is needed too.  It returns a note to show.
func passwordOpensHome(sys system.System, u system.User, current string) (string, error) {
	st, err := sys.HomeState(u)
	if err != nil || !st.Encrypted {
		return "", err
	}
	if current == "" {
		return "", currentPasswordNeeded(u.Name)
	}
	return fmt.Sprintf("%s's home folder opens with the new password now.", u.Name), nil
}

func currentPasswordNeeded(name string) error {
	return core.Usage(fmt.Sprintf("Give the current password too: %s user set-password %s --current-password\nIf it's forgotten, use the recovery key instead: %s encryption recover %s",
		core.CLIName, name, core.CLIName, name),
		"%s's home folder is encrypted, and opens with the current password, so that's needed too.", name)
}

func checkFullName(s string) error {
	if s == "" || len(s) > 128 || strings.ContainsAny(s, ":,\n\r\t\x00") {
		return core.Usage("Use up to 128 characters, without colons, commas or line breaks.",
			"%q can't be used as a full name.", s)
	}
	return nil
}

func checkPassword(pw string) error {
	if err := system.CheckPassword(pw); err != nil {
		return core.Usage("", "That password can't be used: %v.", err)
	}
	return nil
}

type userInfo struct {
	Name     string   `json:"name"`
	FullName string   `json:"full_name"`
	UID      int      `json:"uid"`
	Home     string   `json:"home"`
	Shell    string   `json:"shell"`
	Admin    bool     `json:"admin"`
	Person   bool     `json:"person"`
	Password string   `json:"password,omitempty"` // set, locked or none
	Groups   []string `json:"groups,omitempty"`
	// HomeEncrypted and HomeUnlocked say whether the home folder is
	// encrypted, to open with the password, and whether it's unlocked
	// now; HomeRecoveryKey whether it also opens with a recovery key.
	HomeEncrypted   bool `json:"home_encrypted"`
	HomeUnlocked    bool `json:"home_unlocked,omitempty"`
	HomeRecoveryKey bool `json:"home_has_recovery_key,omitempty"`
	// HomeEncryptAtSignIn says it's to be encrypted at the next sign-in.
	HomeEncryptAtSignIn bool `json:"home_encrypt_at_sign_in,omitempty"`
}

func infoOf(u system.User, adminList []string) userInfo {
	return userInfo{
		Name: u.Name, FullName: u.FullName, UID: u.UID, Home: u.Home, Shell: u.Shell,
		Admin: slices.Contains(adminList, u.Name), Person: u.Person(),
	}
}

func userCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "user list",
				Summary: "List the people who have accounts",
				Args: []registry.Arg{
					{Name: "all", Kind: registry.Bool, Help: "include system accounts such as root"},
				},
				Tier: registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				users, err := sys.Users()
				if err != nil {
					return nil, err
				}
				adminList, err := admins(sys)
				if err != nil {
					return nil, err
				}
				list := []userInfo{}
				var lines []string
				for _, u := range users {
					if !u.Person() && !a.Bool("all") {
						continue
					}
					info := infoOf(u, adminList)
					list = append(list, info)
					role := ""
					if info.Admin {
						role = "administrator"
					} else if !info.Person {
						role = "system"
					}
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-16s %-28s %s", u.Name, u.FullName, role), " "))
				}
				if len(list) == 0 {
					return &core.Result{
						Text: fmt.Sprintf("Nobody has an account yet. Add one with: %s user add NAME", core.CLIName),
						Data: list,
					}, nil
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: list}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "user show",
				Summary: "Show an account's details",
				Args:    []registry.Arg{userArg()},
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				name := a.String("name")
				u, ok, err := findUser(sys, name)
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, core.NotFound("There is no account called %q. Run '%s user list' to see them.", name, core.CLIName)
				}
				adminList, err := admins(sys)
				if err != nil {
					return nil, err
				}
				info := infoOf(u, adminList)
				pw, err := sys.Password(name)
				if err != nil {
					return nil, err
				}
				info.Password = pw
				if strings.HasPrefix(pw, "fp:") {
					info.Password = "set"
				}
				if info.Groups, err = sys.MemberOf(name); err != nil {
					return nil, err
				}
				home := u.Home
				if u.Person() {
					st, err := sys.HomeState(u)
					if err != nil {
						return nil, err
					}
					info.HomeEncrypted, info.HomeUnlocked = st.Encrypted, st.Unlocked
					info.HomeRecoveryKey = st.Encrypted && st.RecoveryKey
					info.HomeEncryptAtSignIn = st.EncryptAtSignIn
					noKey := ""
					if st.Encrypted && !st.RecoveryKey {
						noKey = ", no recovery key"
					}
					switch {
					case st.EncryptAtSignIn:
						home += " (encrypts at the next sign-in)"
					case st.Encrypted && st.Unlocked:
						home += " (encrypted, unlocked" + noKey + ")"
					case st.Encrypted:
						home += " (encrypted, locked" + noKey + ")"
					}
				}
				yes := map[bool]string{true: "yes", false: "no"}
				signIn := map[string]string{"set": "with a password", "locked": "no (no password set)", "none": "without a password"}[info.Password]
				text := fmt.Sprintf("%s (%s)\nUser ID:        %d\nHome folder:    %s\nShell:          %s\nAdministrator:  %s\nCan sign in:    %s",
					u.FullName, u.Name, u.UID, home, u.Shell, yes[info.Admin], signIn)
				if len(info.Groups) > 0 {
					text += "\nGroups:         " + strings.Join(info.Groups, ", ")
				}
				return &core.Result{Text: text, Data: info}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "user add",
				Summary: "Create an account for someone",
				Args: []registry.Arg{
					userArg(),
					{Name: "full-name", Kind: registry.String, Help: "the person's name, such as \"Ada Lovelace\""},
					{Name: "admin", Kind: registry.Bool, Help: "make the account an administrator"},
					{Name: "password", Kind: registry.Secret, Twice: true,
						Help: "set a password now; without one the account can't sign in"},
				},
				Tier: registry.TierSecurity, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				if !userNamePattern.MatchString(name) {
					return nil, core.Usage("Use up to 32 lower-case letters, digits, hyphens and underscores, starting with a letter.",
						"%q can't be used as an account name.", name)
				}
				users, err := sys.Users()
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(users, func(u system.User) bool { return u.Name == name }) {
					return nil, core.Usage(fmt.Sprintf("Pick another name, or see it with: %s user show %s", core.CLIName, name),
						"There's already an account called %s.", name)
				}
				full := a.String("full-name")
				if full == "" {
					full = name
				}
				if err := checkFullName(full); err != nil {
					return nil, err
				}
				pw, hasPW := a["password"]
				if hasPW {
					if err := checkPassword(pw); err != nil {
						return nil, err
					}
				}

				// A home folder left by a deleted account with this name
				// is reused, and the account gets that folder's owner as
				// its user ID so the files are its own again.
				home := "/home/" + name
				exists, huid, hgid, err := sys.Home(home)
				if err != nil {
					return nil, err
				}
				var uid, gid int
				reuse := false
				if exists {
					owner := ""
					for _, u := range users {
						if u.UID == huid {
							owner = u.Name
						}
					}
					if owner != "" || !(system.User{UID: huid}).Person() {
						if owner == "" {
							owner = fmt.Sprintf("user ID %d", huid)
						}
						return nil, core.Usage("", "%s already exists and belongs to %s.", home, owner)
					}
					uid, gid, reuse = huid, hgid, true
				} else if uid, gid, err = sys.NextIDs(); err != nil {
					return nil, err
				}

				attrs := userAttrs{UID: uid, GID: gid, FullName: full, Home: home, Shell: defaultShell}
				intents := []core.Intent{{Kind: KindUser, Target: name, To: attrs.state()}}
				done, note := "Created the account "+name, ""
				if a.Bool("admin") {
					intents = append(intents, core.Intent{Kind: KindMember, Target: memberTarget(system.AdminGroup, name), To: effect.Is("")})
					done += " as an administrator"
				}
				if reuse {
					done += ", using the home folder already at " + home
				}
				if hasPW && reuse {
					st, err := sys.HomeState(system.User{Name: name, UID: uid, GID: gid, Home: home})
					if err != nil {
						return nil, err
					}
					if st.Encrypted {
						return nil, core.Usage(fmt.Sprintf("Add the account without a password, then set one, giving the password it had: %s user set-password %s --current-password", core.CLIName, name),
							"The home folder at %s is encrypted, and opens with the password the account had before.", home)
					}
				}
				if hasPW {
					// Secrets go last; see core.Engine.commit.
					intents = append(intents, core.Intent{Kind: KindPassword, Target: name, To: newPassword, Secret: secrets{Password: pw}.encode()})
				} else {
					note = fmt.Sprintf("It can't sign in until it has a password: %s user set-password %s", core.CLIName, name)
				}
				return &core.Plan{
					Intents: intents,
					Done:    done,
					Note:    note,
					Data:    map[string]any{"name": name, "uid": uid, "home": home},
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "user delete",
				Summary: "Delete an account, keeping its home folder unless asked",
				Args: []registry.Arg{
					userArg(),
					{Name: "remove-home", Kind: registry.Bool,
						Help: "also delete the home folder and everything in it (can't be undone)"},
				},
				Tier: registry.TierSecurity, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				u, err := personAccount(sys, name)
				if err != nil {
					return nil, err
				}
				if ctx.Actor.User == name {
					return nil, core.Usage("Sign in as another administrator to delete it.",
						"You can't delete the account you're using.")
				}
				if err := keepAnAdmin(sys, name, "delete the account"); err != nil {
					return nil, err
				}
				groups, err := sys.MemberOf(name)
				if err != nil {
					return nil, err
				}
				// A request to encrypt the home folder at sign-in goes
				// with the account, and comes back if it does.
				intents := []core.Intent{{Kind: KindHomeEncryptAtSignIn, Target: name, To: effect.Absent},
					{Kind: KindSSHKeys, Target: name, To: effect.Absent},
					{Kind: KindSSHHomeFile, Target: name, To: effect.Absent}}
				for _, g := range groups {
					intents = append(intents, core.Intent{Kind: KindMember, Target: memberTarget(g, name), To: effect.Absent})
				}
				pw, err := sys.Password(name)
				if err != nil {
					return nil, err
				}
				if strings.HasPrefix(pw, "fp:") {
					intents = append(intents, core.Intent{Kind: KindPassword, Target: name, To: effect.Absent})
				}
				intents = append(intents, core.Intent{Kind: KindUser, Target: name, To: effect.Absent})
				done := fmt.Sprintf("Deleted the account %s, keeping its home folder %s", name, u.Home)
				if a.Bool("remove-home") {
					intents = append(intents, core.Intent{Kind: KindHome, Target: u.Home, To: effect.Absent})
					done = fmt.Sprintf("Deleted the account %s and its home folder %s", name, u.Home)
				}
				return &core.Plan{Intents: intents, Done: done}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "user set-password",
				Summary: "Set a new password for an account",
				Args: []registry.Arg{
					userArg(),
					{Name: "password", Kind: registry.Secret, Required: true, Twice: true,
						Help: "the new password"},
					{Name: "current-password", Kind: registry.Secret,
						Help: "the current password, which an encrypted home folder opens with until then"},
				},
				Tier: registry.TierSecurity, Changes: true, NotUndoable: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				name := a.String("name")
				u, err := personAccount(sys, name)
				if err != nil {
					return nil, err
				}
				if err := checkPassword(a.String("password")); err != nil {
					return nil, err
				}
				note, err := passwordOpensHome(sys, u, a.String("current-password"))
				if err != nil {
					return nil, err
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindPassword, Target: name, To: newPassword,
						Secret: secrets{Password: a.String("password"), Current: a.String("current-password")}.encode()}},
					Done: "Set a new password for " + name,
					Note: note,
				}, nil
			},
		},
		adminCommand(sys, true),
		adminCommand(sys, false),
		setUserAttr(sys, "full-name", "Change the full name shown for an account",
			"the new full name, such as \"Ada Lovelace\"",
			func(attrs *userAttrs, v string) error {
				if err := checkFullName(v); err != nil {
					return err
				}
				attrs.FullName = v
				return nil
			}),
		setUserAttr(sys, "shell", "Change the shell an account uses on the command line",
			"the shell, from /etc/shells, such as /bin/sh",
			func(attrs *userAttrs, v string) error {
				shells, err := sys.Shells()
				if err != nil {
					return err
				}
				if !slices.Contains(shells, v) {
					return core.Usage("Choose one of: "+strings.Join(shells, ", "),
						"%s isn't a login shell listed in /etc/shells.", v)
				}
				attrs.Shell = v
				return nil
			}),
	}
}

func adminCommand(sys system.System, grant bool) *core.Command {
	verb, summary := "grant-admin", "Make an account an administrator"
	if !grant {
		verb, summary = "revoke-admin", "Take away an account's administrator rights"
	}
	return &core.Command{
		Spec: registry.Spec{
			Name: "user " + verb, Summary: summary,
			Args: []registry.Arg{userArg()},
			Tier: registry.TierSecurity, Changes: true,
		},
		Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
			name := a.String("name")
			if _, err := personAccount(sys, name); err != nil {
				return nil, err
			}
			to, done, unchanged := effect.Is(""), name+" is now an administrator", name+" is already an administrator."
			if !grant {
				if err := keepAnAdmin(sys, name, "take away their administrator rights"); err != nil {
					return nil, err
				}
				to, done, unchanged = effect.Absent, name+" is no longer an administrator", name+" isn't an administrator."
			}
			return &core.Plan{
				Intents:   []core.Intent{{Kind: KindMember, Target: memberTarget(system.AdminGroup, name), To: to}},
				Done:      done,
				Unchanged: unchanged,
			}, nil
		},
	}
}

// setUserAttr makes a "user set-..." command.  People may change these for
// their own account; changing someone else's needs an administrator.
func setUserAttr(sys system.System, attr, summary, help string, set func(*userAttrs, string) error) *core.Command {
	return &core.Command{
		Spec: registry.Spec{
			Name: "user set-" + attr, Summary: summary,
			Args: []registry.Arg{
				userArg(),
				{Name: attr, Kind: registry.String, Required: true, Positional: true, Help: help},
			},
			Tier: registry.TierOwn, Changes: true,
		},
		Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
			name := a.String("name")
			u, err := personAccount(sys, name)
			if err != nil {
				return nil, err
			}
			attrs := attrsOf(u)
			if err := set(&attrs, a.String(attr)); err != nil {
				return nil, err
			}
			tier := registry.TierOwn
			if ctx.Actor.User != name || ctx.Actor.Kind == "agent" {
				tier = registry.TierSystem
			}
			label := strings.ReplaceAll(attr, "-", " ")
			return &core.Plan{
				Intents:   []core.Intent{{Kind: KindUser, Target: name, To: attrs.state()}},
				Tier:      tier,
				Done:      fmt.Sprintf("Changed %s's %s to %s", name, label, a.String(attr)),
				Unchanged: fmt.Sprintf("%s's %s is already %s.", name, label, a.String(attr)),
			}, nil
		},
	}
}
