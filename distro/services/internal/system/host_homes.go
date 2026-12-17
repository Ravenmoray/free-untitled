package system

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// ownerProperty records a home folder's owner on its file system as
// "uid:gid", so the owner is known while it's locked and its files can't
// be read.
const ownerProperty = "ut:owner"

// homesDataset returns the ZFS file system mounted at HomeRoot and that
// folder's real path, or why home folders there can't be file systems of
// their own.
func (h *Host) homesDataset() (name, root, problem string) {
	root, err := filepath.EvalSymlinks(h.HomeRoot)
	if err != nil {
		return "", h.HomeRoot, h.HomeRoot + " doesn't exist"
	}
	out, err := run("zfs", "list", "-H", "-o", "name,mountpoint", root)
	if err != nil {
		return "", root, h.HomeRoot + " isn't on ZFS"
	}
	name, mp, _ := strings.Cut(strings.TrimSpace(out), "\t")
	if mp != root {
		return "", root, h.HomeRoot + " isn't a ZFS file system of its own"
	}
	return name, root, ""
}

// datasetProps reads some of a dataset's properties; ok is false if it
// doesn't exist.
func datasetProps(ds string, names ...string) (props map[string]string, ok bool, err error) {
	out, err := run("zfs", "get", "-H", "-p", "-o", "property,value", strings.Join(names, ","), ds)
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && strings.Contains(ce.Message, "dataset does not exist") {
			return nil, false, nil
		}
		return nil, false, err
	}
	return parseProps(out), true, nil
}

// homeFS returns the file system a home folder is, if it's one of its
// own, and its owner.
func (h *Host) homeFS(path string) (ds string, uid, gid int, err error) {
	dir, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", 0, 0, nil
	}
	parent, root, problem := h.homesDataset()
	if problem != "" || dir != root {
		return "", 0, 0, nil
	}
	ds = parent + "/" + filepath.Base(path)
	p, ok, err := datasetProps(ds, ownerProperty)
	if err != nil || !ok {
		return "", 0, 0, err
	}
	if u, g, ok := strings.Cut(p[ownerProperty], ":"); ok {
		uid, uerr := strconv.Atoi(u)
		gid, gerr := strconv.Atoi(g)
		if uerr == nil && gerr == nil {
			return ds, uid, gid, nil
		}
	}
	// Made some other way: ask the files, if they can be read.
	st, err := os.Stat(path)
	if err != nil {
		return ds, -1, -1, nil
	}
	sys := st.Sys().(*syscall.Stat_t)
	return ds, int(sys.Uid), int(sys.Gid), nil
}

func (h *Host) HomeState(u User) (HomeState, error) {
	st := HomeState{Path: u.Home, Snapshots: []string{}}
	parent, root, problem := h.homesDataset()
	if problem != "" {
		st.Problem = problem
		return st, nil
	}
	want := filepath.Join(root, u.Name)
	if u.Home != filepath.Join(h.HomeRoot, u.Name) && u.Home != want {
		st.Problem = fmt.Sprintf("only a home folder in %s named after its account can be, and %s's is %s", h.HomeRoot, u.Name, u.Home)
		return st, nil
	}
	st.Parent = parent
	ds := parent + "/" + u.Name
	p, ok, err := datasetProps(ds, "encryption", "keyformat", "encryptionroot", "keystatus", "mounted", "mountpoint")
	if err != nil || !ok {
		return st, err
	}
	st.Dataset = ds
	st.Encrypted = p["encryption"] != "off"
	st.Unlocked = st.Encrypted && p["keystatus"] == "available" && p["mounted"] == "yes"
	switch {
	case st.Encrypted && (p["keyformat"] != "passphrase" || p["encryptionroot"] != ds):
		st.Problem = "it's encrypted in a way that doesn't open with a password"
	case p["mountpoint"] != want:
		st.Problem = fmt.Sprintf("its file system, %s, is mounted at %s instead", ds, p["mountpoint"])
	}
	out, err := run("zfs", "list", "-H", "-t", "snapshot", "-d", "1", "-o", "name", ds)
	if err != nil {
		return st, err
	}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if l != "" {
			st.Snapshots = append(st.Snapshots, l)
		}
	}
	return st, nil
}

func (h *Host) HomeSpace(u User) (used, free int64, err error) {
	st, err := h.HomeState(u)
	if err != nil {
		return 0, 0, err
	}
	if st.Parent == "" {
		return 0, 0, errors.New(st.Problem)
	}
	p, _, err := datasetProps(st.Parent, "available")
	if err != nil {
		return 0, 0, err
	}
	if free, err = strconv.ParseInt(p["available"], 10, 64); err != nil {
		return 0, 0, err
	}
	if st.Dataset != "" {
		p, _, err := datasetProps(st.Dataset, "referenced")
		if err != nil {
			return 0, 0, err
		}
		used, err = strconv.ParseInt(p["referenced"], 10, 64)
		return used, free, err
	}
	// du -x stays on /home's file system.
	out, err := run("du", "-s", "-k", "-x", u.Home)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) == 0 {
		return 0, 0, fmt.Errorf("du printed nothing for %s", u.Home)
	}
	kb, err := strconv.ParseInt(f[0], 10, 64)
	return kb * 1024, free, err
}

func (h *Host) SignedIn(u User) (bool, error) {
	// pgrep exits 1 when nothing matches.
	err := exec.Command("pgrep", "-U", strconv.Itoa(u.UID)).Run()
	switch {
	case err == nil:
		return true, nil
	case exitCode(err) == 1:
		return false, nil
	}
	return false, fmt.Errorf("couldn't tell whether %s is signed in: %w", u.Name, err)
}

// checkPassword returns a WrongPasswordError unless password is the one
// the account signs in with.
func (h *Host) checkPassword(name, password string) error {
	hash, ok, err := h.passwordHash(name)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("there is no account %s", name)
	}
	match, err := MatchPassword(hash, password)
	if err != nil {
		return fmt.Errorf("couldn't check %s's password: %w", name, err)
	}
	if !match {
		return &WrongPasswordError{Name: name}
	}
	return nil
}

// readyToMove returns why a home folder can't be moved into or out of
// encryption right now, if it can't.
func (h *Host) readyToMove(u User, st HomeState) error {
	switch {
	case st.Problem != "":
		return errors.New(st.Problem)
	case len(st.Snapshots) > 0:
		return fmt.Errorf("its file system has snapshots (%s)", strings.Join(st.Snapshots, ", "))
	}
	in, err := h.SignedIn(u)
	if err != nil {
		return err
	}
	if in {
		return &SignedInError{Name: u.Name}
	}
	return nil
}

func (h *Host) EncryptHome(u User, password string) error {
	st, err := h.HomeState(u)
	if err != nil {
		return err
	}
	if st.Encrypted {
		return nil
	}
	if err := h.readyToMove(u, st); err != nil {
		return err
	}
	if len(password) < MinKeyPassword {
		return fmt.Errorf("the password is shorter than %d characters, the least ZFS takes", MinKeyPassword)
	}
	if err := h.checkPassword(u.Name, password); err != nil {
		return err
	}
	if err := h.moveHome(u, st, password); err != nil {
		return err
	}
	// Nobody is signed in to use it, so lock it.  If that fails it
	// stays unlocked, which "encryption status" shows, until the
	// person signs in and out or the computer restarts.
	h.lockHome(st.Parent + "/" + u.Name)
	return nil
}

func (h *Host) DecryptHome(u User) error {
	st, err := h.HomeState(u)
	if err != nil {
		return err
	}
	if !st.Encrypted {
		return nil
	}
	if !st.Unlocked {
		return ErrHomeLocked
	}
	if err := h.readyToMove(u, st); err != nil {
		return err
	}
	return h.moveHome(u, st, "")
}

// moveHome copies a home folder into a new file system, encrypted with
// password if there is one and not encrypted otherwise, and puts it in
// the home folder's place.  Until then the home folder is untouched, and
// if putting the new one in place fails, the old one goes back.
func (h *Host) moveHome(u User, st HomeState, password string) error {
	encrypt := password != ""
	ds := st.Parent + "/" + u.Name
	suffix, asideSuffix := ".decrypting", ".encrypted"
	if encrypt {
		suffix, asideSuffix = ".encrypting", ".unencrypted"
	}
	tmp := ds + suffix

	top, err := os.Stat(u.Home)
	if err != nil {
		return err
	}
	owner := top.Sys().(*syscall.Stat_t)
	uid, gid := int(owner.Uid), int(owner.Gid)

	args := []string{"create", "-o", fmt.Sprintf("%s=%d:%d", ownerProperty, uid, gid)}
	if encrypt {
		// The key is the password, read from standard input, exactly
		// as pam_zfs_key derives it when the person signs in.
		args = append(args, "-o", "encryption=on", "-o", "keyformat=passphrase", "-o", "keylocation=prompt")
	}
	if err := runIn(password+"\n", "zfs", append(args, tmp)...); err != nil {
		return err
	}
	// It has no snapshots, so destroying it never takes more than it.
	discard := func() { run("zfs", "destroy", tmp) }
	p, _, err := datasetProps(tmp, "mountpoint")
	if err != nil {
		discard()
		return err
	}
	tmpPath := p["mountpoint"]
	if err := os.Chown(tmpPath, uid, gid); err != nil {
		discard()
		return err
	}
	if err := os.Chmod(tmpPath, top.Mode().Perm()); err != nil {
		discard()
		return err
	}
	if err := copyTree(u.Home, tmpPath); err != nil {
		discard()
		return err
	}

	// Set the old home folder aside and put the new one in its place.
	var aside string
	var putBack func() error
	if st.Dataset != "" {
		aside = ds + asideSuffix
		if _, err := run("zfs", "rename", ds, aside); err != nil {
			discard()
			return err
		}
		putBack = func() error { _, err := run("zfs", "rename", aside, ds); return err }
	} else {
		aside = filepath.Join(filepath.Dir(u.Home), "."+u.Name+asideSuffix)
		if err := os.Rename(u.Home, aside); err != nil {
			discard()
			return err
		}
		putBack = func() error { return os.Rename(aside, u.Home) }
	}
	if _, err := run("zfs", "rename", tmp, ds); err != nil {
		if perr := putBack(); perr != nil {
			return fmt.Errorf("%w; putting the old home folder back failed too, so it's at %s: %v", err, aside, perr)
		}
		discard()
		return err
	}

	// The old copy goes.
	if st.Dataset != "" {
		_, err = run("zfs", "destroy", aside)
	} else {
		err = removeTree(aside)
	}
	if err != nil {
		return fmt.Errorf("the home folder was moved, but deleting the old copy at %s failed: %w", aside, err)
	}
	return nil
}

// copyTree copies a folder's contents with their owners, permissions,
// ACLs, extended attributes and file flags.  Sockets can't be copied and
// tar leaves them out with a warning; the programs that made them make
// them again.
func copyTree(from, to string) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	c := exec.Command("tar", "-c", "-f", "-", "--format", "pax", "--acls", "--xattrs", "--fflags", "-C", from, ".")
	x := exec.Command("tar", "-x", "-p", "-f", "-", "--numeric-owner", "--acls", "--xattrs", "--fflags", "-C", to)
	var cerr, xerr bytes.Buffer
	c.Stdout, c.Stderr = w, &cerr
	x.Stdin, x.Stderr = r, &xerr
	if err := x.Start(); err != nil {
		r.Close()
		w.Close()
		return err
	}
	cstart := c.Start()
	r.Close()
	w.Close()
	var cwait error
	if cstart == nil {
		cwait = c.Wait()
	}
	xwait := x.Wait()
	switch {
	case cstart != nil:
		return cstart
	case cwait != nil:
		return fmt.Errorf("couldn't read the files to copy: %s", strings.TrimSpace(cerr.String()))
	case xwait != nil:
		return fmt.Errorf("couldn't copy the files: %s", strings.TrimSpace(xerr.String()))
	}
	return nil
}

// removeTree deletes a folder and everything in it, file flags such as
// schg included.
func removeTree(path string) error {
	run("chflags", "-R", "-P", "0", path)
	return os.RemoveAll(path)
}

func (h *Host) UnlockHome(u User, password string) error {
	st, err := h.HomeState(u)
	if err != nil {
		return err
	}
	switch {
	case !st.Encrypted:
		return errors.New("the home folder isn't encrypted")
	case st.Problem != "":
		return errors.New(st.Problem)
	case st.Unlocked:
		return nil
	}
	p, _, err := datasetProps(st.Dataset, "keystatus")
	if err != nil {
		return err
	}
	if p["keystatus"] != "available" {
		if err := runIn(password+"\n", "zfs", "load-key", st.Dataset); err != nil {
			var ce *CommandError
			if errors.As(err, &ce) && strings.Contains(ce.Message, "Incorrect key") {
				return &WrongPasswordError{Name: u.Name}
			}
			return err
		}
	}
	if _, err := run("zfs", "mount", st.Dataset); err != nil {
		run("zfs", "unload-key", st.Dataset)
		return err
	}
	return nil
}

func (h *Host) LockHome(u User) error {
	st, err := h.HomeState(u)
	if err != nil {
		return err
	}
	if !st.Encrypted {
		return errors.New("the home folder isn't encrypted")
	}
	return h.lockHome(st.Dataset)
}

// lockHome unmounts a home folder's file system and unloads its key.
func (h *Host) lockHome(ds string) error {
	p, _, err := datasetProps(ds, "mounted", "keystatus")
	if err != nil {
		return err
	}
	if p["mounted"] == "yes" {
		if _, err := run("zfs", "unmount", ds); err != nil {
			var ce *CommandError
			if errors.As(err, &ce) && strings.Contains(ce.Message, "busy") {
				return errors.New("the home folder is in use")
			}
			return err
		}
	}
	if p["keystatus"] == "available" {
		_, err = run("zfs", "unload-key", ds)
	}
	return err
}
