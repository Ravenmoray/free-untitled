package system

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

// Accounts are changed with pw(8), so the system's own rules (pw.conf,
// login.conf password format, group handling) apply exactly as they would
// by hand.  The account files are read directly, which is what getpwent
// does for local accounts.

// runIn runs a command with the given standard input.  Use it to pass
// passwords, which must never be on a command line.
func runIn(stdin, name string, args ...string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return &CommandError{Command: name, Err: err, Message: msg}
	}
	return nil
}

// readColonFile reads a colon-separated account file such as /etc/passwd,
// skipping comments and NIS lines.
func readColonFile(path string, fields int) ([][]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out [][]string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == '#' || line[0] == '+' || line[0] == '-' {
			continue
		}
		f := strings.Split(line, ":")
		if len(f) != fields {
			continue
		}
		out = append(out, f)
	}
	return out, sc.Err()
}

func (h *Host) etc(name string) string { return filepath.Join(h.Etc, name) }

func (h *Host) Users() ([]User, error) {
	rows, err := readColonFile(h.etc("passwd"), 7)
	if err != nil {
		return nil, err
	}
	var users []User
	for _, f := range rows {
		uid, err1 := strconv.Atoi(f[2])
		gid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil {
			continue
		}
		full, _, _ := strings.Cut(f[4], ",")
		// In the BSD convention "&" stands for the login name,
		// capitalized: root is "Charlie &".
		if f[0] != "" {
			full = strings.ReplaceAll(full, "&", strings.ToUpper(f[0][:1])+f[0][1:])
		}
		users = append(users, User{Name: f[0], UID: uid, GID: gid, FullName: full, Home: f[5], Shell: f[6]})
	}
	return users, nil
}

func (h *Host) user(name string) (User, bool, error) {
	users, err := h.Users()
	if err != nil {
		return User{}, false, err
	}
	for _, u := range users {
		if u.Name == name {
			return u, true, nil
		}
	}
	return User{}, false, nil
}

type group struct {
	name    string
	gid     int
	members []string
}

func (h *Host) groups() ([]group, error) {
	rows, err := readColonFile(h.etc("group"), 4)
	if err != nil {
		return nil, err
	}
	var out []group
	for _, f := range rows {
		gid, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		g := group{name: f[0], gid: gid}
		if f[3] != "" {
			g.members = strings.Split(f[3], ",")
		}
		out = append(out, g)
	}
	return out, nil
}

func (h *Host) AddUser(u User) error {
	groups, err := h.groups()
	if err != nil {
		return err
	}
	// Use the group with the account's group ID if there is one, as
	// there is when restoring an account whose group was shared.
	// Otherwise make a group named after the account, as pw would.
	if !slices.ContainsFunc(groups, func(g group) bool { return g.gid == u.GID }) {
		if _, err := run("pw", "groupadd", "-n", u.Name, "-g", strconv.Itoa(u.GID)); err != nil {
			return err
		}
	}
	args := []string{"useradd", "-n", u.Name, "-u", strconv.Itoa(u.UID), "-g", strconv.Itoa(u.GID),
		"-c", u.FullName, "-d", u.Home, "-s", u.Shell, "-w", "no"}
	exists, _, _, err := h.Home(u.Home)
	if err != nil {
		return err
	}
	if !exists {
		// Only make the home folder when it's missing: on an existing
		// one, pw -m would reset its permissions.
		args = append(args, "-m")
	}
	if _, err := run("pw", args...); err != nil {
		return err
	}
	return h.restoreSetAside(u)
}

func (h *Host) UpdateUser(u User) error {
	_, err := run("pw", "usermod", "-n", u.Name, "-c", u.FullName, "-s", u.Shell)
	return err
}

// accountFiles are the files pw userdel deletes even when it keeps the
// home folder.
func (h *Host) accountFiles(u User) []string {
	return []string{filepath.Join(h.CronTabs, u.Name), filepath.Join(h.MailDir, u.Name)}
}

// setAsideName is the name a file has while it is set aside.
func setAsideName(path string) string { return filepath.Base(filepath.Dir(path)) }

// setAsideDir is where an account's files wait after it is deleted.  The
// user ID is part of the name so a new account that only shares the name
// never gets them.
func (h *Host) setAsideDir(name string, uid int) string {
	return filepath.Join(h.Stash, fmt.Sprintf("%s.%d", name, uid))
}

func (h *Host) RemoveUser(name string) error {
	u, ok, err := h.user(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	dir := h.setAsideDir(u.Name, u.UID)
	var moved [][2]string
	putBack := func() {
		for _, m := range moved {
			moveFile(m[1], m[0])
		}
	}
	for _, path := range h.accountFiles(u) {
		fi, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		// pw useradd makes an empty mailbox, and makes one again if
		// the account comes back, so an empty file holds nothing to
		// keep.
		if err == nil && fi.Mode().IsRegular() && fi.Size() == 0 {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			putBack()
			return err
		}
		to := filepath.Join(dir, setAsideName(path))
		if err := moveFile(path, to); err != nil {
			putBack()
			return fmt.Errorf("couldn't set aside %s: %w", path, err)
		}
		moved = append(moved, [2]string{path, to})
	}
	if _, err := run("pw", "userdel", "-n", name); err != nil {
		putBack()
		return err
	}
	return nil
}

func (h *Host) restoreSetAside(u User) error {
	dir := h.setAsideDir(u.Name, u.UID)
	if _, err := os.Stat(dir); err != nil {
		return nil
	}
	kept := false
	for _, path := range h.accountFiles(u) {
		from := filepath.Join(dir, setAsideName(path))
		if _, err := os.Lstat(from); err != nil {
			continue
		}
		// pw useradd makes an empty mailbox; replace that, but never
		// anything with something in it.
		if st, err := os.Lstat(path); err == nil {
			if !st.Mode().IsRegular() || st.Size() != 0 {
				kept = true
				continue
			}
			if err := os.Remove(path); err != nil {
				return err
			}
		}
		// The files keep their owners and permissions as they move.
		if err := moveFile(from, path); err != nil {
			return fmt.Errorf("couldn't restore %s: %w", path, err)
		}
	}
	if kept {
		return nil
	}
	return os.Remove(dir)
}

// moveFile renames a file, copying it when the two paths are on
// different file systems (/var/mail is its own ZFS dataset).
func moveFile(from, to string) error {
	err := os.Rename(from, to)
	if err == nil || !errors.Is(err, syscall.EXDEV) {
		return err
	}
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, st.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(to)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(to)
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if sys, ok := st.Sys().(*syscall.Stat_t); ok {
		os.Lchown(to, int(sys.Uid), int(sys.Gid))
	}
	os.Chtimes(to, st.ModTime(), st.ModTime())
	return os.Remove(from)
}

func (h *Host) NextIDs() (int, int, error) {
	// pw usernext prints the next free user and group IDs as uid:gid.
	out, err := run("pw", "usernext")
	if err != nil {
		return 0, 0, err
	}
	u, g, ok := strings.Cut(strings.TrimSpace(out), ":")
	uid, err1 := strconv.Atoi(u)
	gid, err2 := strconv.Atoi(g)
	if !ok || err1 != nil || err2 != nil {
		return 0, 0, fmt.Errorf("pw usernext printed %q", out)
	}
	return uid, gid, nil
}

func (h *Host) GroupMembers(name string) ([]string, error) {
	groups, err := h.groups()
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.name == name {
			return g.members, nil
		}
	}
	return nil, fmt.Errorf("there is no group %s", name)
}

func (h *Host) MemberOf(user string) ([]string, error) {
	groups, err := h.groups()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, g := range groups {
		if slices.Contains(g.members, user) {
			out = append(out, g.name)
		}
	}
	return out, nil
}

func (h *Host) AddToGroup(group, user string) error {
	_, err := run("pw", "groupmod", "-n", group, "-m", user)
	return err
}

func (h *Host) RemoveFromGroup(group, user string) error {
	_, err := run("pw", "groupmod", "-n", group, "-d", user)
	return err
}

// passwordHash reads an account's password hash from master.passwd,
// which only root can read.
func (h *Host) passwordHash(name string) (string, bool, error) {
	rows, err := readColonFile(h.etc("master.passwd"), 10)
	if err != nil {
		return "", false, err
	}
	for _, f := range rows {
		if f[0] == name {
			return f[1], true, nil
		}
	}
	return "", false, nil
}

// Fingerprint identifies a password hash without revealing it.  The hash
// is salted, so the fingerprint can't be used to guess the password.
func Fingerprint(hash string) string {
	sum := sha256.Sum256([]byte(hash))
	return "fp:" + hex.EncodeToString(sum[:8])
}

// PasswordState describes a password hash as Password does.
func PasswordState(hash string) string {
	switch {
	case hash == "":
		return "none"
	case strings.HasPrefix(hash, "*"): // "*", or "*LOCKED*" from pw lock
		return "locked"
	}
	return Fingerprint(hash)
}

func (h *Host) Password(name string) (string, error) {
	hash, ok, err := h.passwordHash(name)
	if err != nil || !ok {
		return "", err
	}
	return PasswordState(hash), nil
}

// CheckPassword returns why a password can't be used, or nil.  pw(8)
// reads one line of at most 128 bytes.
func CheckPassword(pw string) error {
	switch {
	case pw == "":
		return errors.New("the password is empty")
	case strings.ContainsAny(pw, "\r\n\x00"):
		return errors.New("the password has a line break in it")
	case len(pw) > 128:
		return errors.New("the password is longer than 128 bytes")
	}
	return nil
}

func (h *Host) SetPassword(name, password string) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	u, ok, err := h.user(name)
	if err != nil {
		return err
	}
	var home HomeState
	if ok && u.Person() {
		if home, err = h.HomeState(u); err != nil {
			return err
		}
	}
	var oldHash string
	if home.Encrypted {
		// The home folder opens with the password, so its key changes
		// with it, and that needs the key loaded.
		switch {
		case !home.Unlocked:
			return fmt.Errorf("%s's home folder is encrypted with the current password and is locked: %w", name, ErrHomeLocked)
		case len(password) < MinKeyPassword:
			return fmt.Errorf("%s's home folder is encrypted with the password, so it needs at least %d characters", name, MinKeyPassword)
		}
		if oldHash, _, err = h.passwordHash(name); err != nil {
			return err
		}
	}
	// -h 0: read the new password from standard input and hash it in
	// the format login.conf asks for.
	if err := runIn(password+"\n", "pw", "usermod", "-n", name, "-h", "0"); err != nil {
		return err
	}
	if !home.Encrypted {
		return nil
	}
	err = runIn(password+"\n", "zfs", "change-key", "-o", "keyformat=passphrase", "-o", "keylocation=prompt", home.Dataset)
	if err == nil {
		return nil
	}
	// Put the old password back, so the password and the key stay one.
	if rerr := runIn(oldHash+"\n", "pw", "usermod", "-n", name, "-H", "0"); rerr != nil {
		return fmt.Errorf("couldn't change the home folder's key (%v), and putting the old password back failed too: %w", err, rerr)
	}
	return fmt.Errorf("couldn't change the home folder's key, so the password wasn't changed: %w", err)
}

func (h *Host) passwordFile(fingerprint string) string {
	return filepath.Join(h.Stash, "passwords", strings.TrimPrefix(fingerprint, "fp:"))
}

func (h *Host) LockPassword(name string) error {
	hash, ok, err := h.passwordHash(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	if PasswordState(hash) == "locked" {
		return nil
	}
	if hash != "" {
		path := h.passwordFile(Fingerprint(hash))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		if err := writeFileSync(path, []byte(hash+"\n"), 0o600); err != nil {
			return err
		}
	}
	// -H 0: read an already-hashed password; "*" can't match anything.
	return runIn("*\n", "pw", "usermod", "-n", name, "-H", "0")
}

func (h *Host) RestorePassword(name, fingerprint string) error {
	path := h.passwordFile(fingerprint)
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("the old password for %s wasn't kept: %w", name, err)
	}
	hash := strings.TrimSuffix(string(b), "\n")
	if Fingerprint(hash) != fingerprint {
		return fmt.Errorf("the kept password for %s doesn't match", name)
	}
	if err := runIn(hash+"\n", "pw", "usermod", "-n", name, "-H", "0"); err != nil {
		return err
	}
	return os.Remove(path)
}

func writeFileSync(path string, b []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (h *Host) Home(path string) (bool, int, int, error) {
	// A home folder that's a file system of its own exists even while
	// it's locked, with its owner recorded on it.
	if ds, uid, gid, err := h.homeFS(path); err != nil || ds != "" {
		return ds != "", uid, gid, err
	}
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, 0, 0, nil
	}
	if err != nil {
		return false, 0, 0, err
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return true, -1, -1, nil
	}
	return true, int(sys.Uid), int(sys.Gid), nil
}

func (h *Host) RemoveHome(path string) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return fmt.Errorf("%q isn't a clean absolute path", path)
	}
	// The folder must sit directly in /home (or /usr/home, which /home
	// often links to), wherever those really are.
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return err
	}
	var roots []string
	for _, r := range []string{h.HomeRoot, "/usr/home"} {
		if real, err := filepath.EvalSymlinks(r); err == nil {
			roots = append(roots, real)
		}
	}
	if !slices.Contains(roots, parent) {
		return fmt.Errorf("%s isn't in %s, so it won't be deleted", path, h.HomeRoot)
	}
	ds, uid, _, err := h.homeFS(path)
	if err != nil {
		return err
	}
	if ds != "" {
		// A file system of its own, such as an encrypted home folder,
		// goes with its snapshots, locked or not.
		if err := h.removableHome(path, uid); err != nil {
			return err
		}
		if _, err := run("zfs", "destroy", "-r", ds); err != nil {
			return err
		}
		os.Remove(path) // the empty mount point, if it's left
		return os.RemoveAll(h.setAsideDir(filepath.Base(path), uid))
	}
	st, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("%s isn't a folder, so it won't be deleted", path)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("can't tell who owns %s", path)
	}
	uid = int(sys.Uid)
	if err := h.removableHome(path, uid); err != nil {
		return err
	}
	if err := os.RemoveAll(path); err != nil {
		return err
	}
	// Whatever was set aside for the account goes with its home.
	return os.RemoveAll(h.setAsideDir(filepath.Base(path), uid))
}

// removableHome returns why a home folder owned by uid mustn't be
// deleted, if it mustn't.
func (h *Host) removableHome(path string, uid int) error {
	if !(User{UID: uid}).Person() {
		return fmt.Errorf("%s belongs to a system account, so it won't be deleted", path)
	}
	users, err := h.Users()
	if err != nil {
		return err
	}
	for _, u := range users {
		if u.UID == uid {
			return fmt.Errorf("%s belongs to %s, who still has an account", path, u.Name)
		}
	}
	return nil
}

func (h *Host) Shells() ([]string, error) {
	b, err := os.ReadFile(h.etc("shells"))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && line[0] == '/' {
			out = append(out, line)
		}
	}
	return out, nil
}
