package system

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// fakeAccounts is the account part of Fake.  It starts with root and one
// administrator, ada, who has a password.
type fakeAccounts struct {
	users     map[string]User
	hashes    map[string]string // name -> password hash
	groups    map[string]*fakeGroup
	homes     map[string][2]int // path -> owner uid, gid
	keptHash  map[string]string // fingerprint -> hash
	nextID    int
	hashCount int
}

type fakeGroup struct {
	gid     int
	members []string
}

func newFakeAccounts() fakeAccounts {
	a := fakeAccounts{
		users: map[string]User{
			"root": {Name: "root", UID: 0, GID: 0, FullName: "Charlie Root", Home: "/root", Shell: "/bin/sh"},
			"ada":  {Name: "ada", UID: 1001, GID: 1001, FullName: "Ada", Home: "/home/ada", Shell: "/bin/sh"},
		},
		hashes: map[string]string{"root": "*"},
		groups: map[string]*fakeGroup{
			"wheel":    {gid: 0, members: []string{"root", "ada"}},
			"operator": {gid: 5, members: []string{"root"}},
			"video":    {gid: 44},
			"ada":      {gid: 1001},
		},
		homes:    map[string][2]int{"/home/ada": {1001, 1001}},
		keptHash: map[string]string{},
		nextID:   1002,
	}
	a.hashes["ada"] = a.hash("ada's password")
	return a
}

// hash stands in for crypt(3): like a salted hash, the same password
// hashes differently each time.
func (a *fakeAccounts) hash(password string) string {
	a.hashCount++
	salt := fmt.Sprintf("salt%d", a.hashCount)
	sum := sha256.Sum256([]byte(salt + password))
	return "$6$" + salt + "$" + hex.EncodeToString(sum[:])
}

func (f *Fake) Users() ([]User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []User
	for _, u := range f.acct.users {
		out = append(out, u)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out, nil
}

func (f *Fake) AddUser(u User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("useradd", u.Name); err != nil {
		return err
	}
	a := &f.acct
	if _, ok := a.users[u.Name]; ok {
		return fmt.Errorf("pw: login name `%s' already exists", u.Name)
	}
	hasGroup := false
	for _, g := range a.groups {
		hasGroup = hasGroup || g.gid == u.GID
	}
	if !hasGroup {
		a.groups[u.Name] = &fakeGroup{gid: u.GID}
	}
	a.users[u.Name] = u
	a.hashes[u.Name] = "*"
	if _, ok := a.homes[u.Home]; !ok {
		a.homes[u.Home] = [2]int{u.UID, u.GID}
	}
	a.nextID = max(a.nextID, u.UID+1)
	return nil
}

func (f *Fake) UpdateUser(u User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("usermod", u.Name); err != nil {
		return err
	}
	old, ok := f.acct.users[u.Name]
	if !ok {
		return fmt.Errorf("pw: no such user `%s'", u.Name)
	}
	old.FullName, old.Shell = u.FullName, u.Shell
	f.acct.users[u.Name] = old
	return nil
}

func (f *Fake) RemoveUser(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("userdel", name); err != nil {
		return err
	}
	a := &f.acct
	u, ok := a.users[name]
	if !ok {
		return fmt.Errorf("pw: no such user `%s'", name)
	}
	delete(a.users, name)
	delete(a.hashes, name)
	// Like pw: drop the user's own group if nobody else is in it, and
	// take the user out of every group.
	if g, ok := a.groups[name]; ok && g.gid == u.GID && len(g.members) == 0 {
		delete(a.groups, name)
	}
	for _, g := range a.groups {
		g.members = slices.DeleteFunc(g.members, func(m string) bool { return m == name })
	}
	return nil
}

func (f *Fake) NextIDs() (int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.acct.nextID, f.acct.nextID, nil
}

func (f *Fake) GroupMembers(group string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.acct.groups[group]
	if !ok {
		return nil, fmt.Errorf("there is no group %s", group)
	}
	return slices.Clone(g.members), nil
}

func (f *Fake) MemberOf(user string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for name, g := range f.acct.groups {
		if slices.Contains(g.members, user) {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (f *Fake) AddToGroup(group, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("groupmod", group+":"+user); err != nil {
		return err
	}
	g, ok := f.acct.groups[group]
	if !ok {
		return fmt.Errorf("pw: unknown group `%s'", group)
	}
	if _, ok := f.acct.users[user]; !ok {
		return fmt.Errorf("pw: user `%s' does not exist", user)
	}
	if !slices.Contains(g.members, user) {
		g.members = append(g.members, user)
	}
	return nil
}

func (f *Fake) RemoveFromGroup(group, user string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("groupmod", group+":"+user); err != nil {
		return err
	}
	g, ok := f.acct.groups[group]
	if !ok {
		return fmt.Errorf("pw: unknown group `%s'", group)
	}
	g.members = slices.DeleteFunc(g.members, func(m string) bool { return m == user })
	return nil
}

func (f *Fake) Password(name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	hash, ok := f.acct.hashes[name]
	if !ok {
		return "", nil
	}
	return PasswordState(hash), nil
}

func (f *Fake) SetPassword(name, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("password", name); err != nil {
		return err
	}
	if err := CheckPassword(password); err != nil {
		return err
	}
	if _, ok := f.acct.users[name]; !ok {
		return fmt.Errorf("pw: no such user `%s'", name)
	}
	// As on FreeBSD, a home folder encrypted with the password gets the
	// new one as its key, and that needs it unlocked.
	fh := f.fsHomes[name]
	if fh != nil && fh.encrypted {
		switch {
		case !fh.unlocked:
			return fmt.Errorf("%s's home folder is encrypted with the current password and is locked: %w", name, ErrHomeLocked)
		case len(password) < MinKeyPassword:
			return fmt.Errorf("%s's home folder is encrypted with the password, so it needs at least %d characters", name, MinKeyPassword)
		}
		if err := f.fail("rekey", name); err != nil {
			return fmt.Errorf("couldn't change the home folder's key, so the password wasn't changed: %w", err)
		}
		fh.key = password
	}
	f.acct.hashes[name] = f.acct.hash(password)
	return nil
}

// PasswordIs reports whether an account's password is the given one.
// Tests use it; a real system would ask PAM.
func (f *Fake) PasswordIs(name, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.passwordIs(name, password)
}

func (f *Fake) passwordIs(name, password string) bool {
	hash := f.acct.hashes[name]
	salt, _, ok := strings.Cut(strings.TrimPrefix(hash, "$6$"), "$")
	if !ok {
		return false
	}
	sum := sha256.Sum256([]byte(salt + password))
	return hash == "$6$"+salt+"$"+hex.EncodeToString(sum[:])
}

func (f *Fake) LockPassword(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("lock", name); err != nil {
		return err
	}
	hash, ok := f.acct.hashes[name]
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	if PasswordState(hash) == "locked" {
		return nil
	}
	if hash != "" {
		f.acct.keptHash[Fingerprint(hash)] = hash
	}
	f.acct.hashes[name] = "*"
	return nil
}

func (f *Fake) RestorePassword(name, fingerprint string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	hash, ok := f.acct.keptHash[fingerprint]
	if !ok {
		return fmt.Errorf("the old password for %s wasn't kept", name)
	}
	if _, ok := f.acct.users[name]; !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	f.acct.hashes[name] = hash
	delete(f.acct.keptHash, fingerprint)
	return nil
}

func (f *Fake) Home(path string) (bool, int, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	owner, ok := f.acct.homes[path]
	return ok, owner[0], owner[1], nil
}

func (f *Fake) RemoveHome(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("rmhome", path); err != nil {
		return err
	}
	owner, ok := f.acct.homes[path]
	if !ok {
		return fmt.Errorf("%s doesn't exist", path)
	}
	if !strings.HasPrefix(path, "/home/") || strings.Count(path, "/") != 2 {
		return fmt.Errorf("%s isn't in /home, so it won't be deleted", path)
	}
	for _, u := range f.acct.users {
		if u.UID == owner[0] {
			return fmt.Errorf("%s belongs to %s, who still has an account", path, u.Name)
		}
	}
	delete(f.acct.homes, path)
	delete(f.fsHomes, strings.TrimPrefix(path, "/home/"))
	return nil
}

func (f *Fake) Shells() ([]string, error) {
	return []string{"/bin/sh", "/bin/csh", "/bin/tcsh", "/usr/local/bin/zsh"}, nil
}
