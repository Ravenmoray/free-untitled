package system

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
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

// childDatasets lists the file systems directly under parent.
func childDatasets(parent string) (map[string]bool, error) {
	out, err := run("zfs", "list", "-H", "-o", "name", "-d", "1", parent)
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		names[l] = true
	}
	return names, nil
}

// Moving a home folder into or out of encryption copies it to a new file
// system named ds+".encrypting" or ds+".decrypting", sets the old one
// aside as ds+".unencrypted" or ds+".encrypted" (a folder that isn't a
// file system of its own becomes .NAME.unencrypted beside it), renames
// the new one into place and deletes the old one.
var (
	moveCopySuffixes  = []string{".encrypting", ".decrypting"}
	moveAsideSuffixes = []string{".unencrypted", ".encrypted"}
)

func asideFolder(root, name string) string {
	return filepath.Join(root, "."+name+".unencrypted")
}

// moveLeftovers lists what a move that was cut off left behind.
func moveLeftovers(children map[string]bool, ds, root, name string) []string {
	var out []string
	for _, suffix := range append(append([]string{}, moveCopySuffixes...), moveAsideSuffixes...) {
		if children[ds+suffix] {
			out = append(out, ds+suffix)
		}
	}
	if _, err := os.Lstat(asideFolder(root, name)); err == nil {
		out = append(out, asideFolder(root, name))
	}
	return out
}

// moveSetAside says whether a move that was cut off set the old home
// folder aside.
func moveSetAside(children map[string]bool, ds, root, name string) bool {
	for _, suffix := range moveAsideSuffixes {
		if children[ds+suffix] {
			return true
		}
	}
	return exists(asideFolder(root, name))
}

func (h *Host) HomeState(u User) (HomeState, error) {
	st := HomeState{Path: u.Home, Snapshots: []string{}}
	requested, err := h.encryptRequested(u)
	if err != nil {
		return st, err
	}
	st.EncryptAtSignIn = requested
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
	children, err := childDatasets(parent)
	if err != nil {
		return st, err
	}
	if left := moveLeftovers(children, ds, root, u.Name); len(left) > 0 {
		st.Problem = fmt.Sprintf("a move into or out of encryption was cut off and left %s behind; restarting the computer tidies it up", strings.Join(left, " and "))
		if !children[ds] && !vacant(u.Home) && moveSetAside(children, ds, root, u.Name) {
			st.Problem = fmt.Sprintf("a move into or out of encryption was cut off and left %s behind, and %s holds files too, so it's not clear which is the home folder", strings.Join(left, " and "), u.Home)
		}
	}
	if !children[ds] {
		return st, nil
	}
	p, ok, err := datasetProps(ds, "encryption", "keyformat", "encryptionroot", "keystatus", "mounted", "mountpoint")
	if err != nil || !ok {
		return st, err
	}
	st.Dataset = ds
	st.Encrypted = p["encryption"] != "off"
	st.Unlocked = st.Encrypted && p["keystatus"] == "available" && p["mounted"] == "yes"
	st.EncryptAtSignIn = requested && !st.Encrypted
	switch {
	case st.Problem != "":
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
	// It's done, so stop asking for it.  If that fails the request is
	// ignored while the home folder is encrypted.
	h.SetEncryptAtSignIn(u, false)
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
	if err := h.moveHome(u, st, ""); err != nil {
		return err
	}
	// A request left from before it was encrypted mustn't encrypt it
	// again.
	return h.SetEncryptAtSignIn(u, false)
}

// requestFile is where a request to encrypt an account's home folder at
// sign-in is kept.
func (h *Host) requestFile(name string) (string, error) {
	if h.HomeRequests == "" || name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return "", fmt.Errorf("can't keep a request for the account %q", name)
	}
	return filepath.Join(h.HomeRequests, name), nil
}

// encryptRequested reports whether there's a request to encrypt the
// home folder at sign-in.  It holds the account's user ID, so one left
// by a deleted account doesn't apply to a new one of the same name.
func (h *Host) encryptRequested(u User) (bool, error) {
	path, err := h.requestFile(u.Name)
	if err != nil {
		return false, nil
	}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return false, nil
	case err != nil:
		return false, err
	}
	return strings.TrimSpace(string(b)) == strconv.Itoa(u.UID), nil
}

func (h *Host) SetEncryptAtSignIn(u User, on bool) error {
	path, err := h.requestFile(u.Name)
	if err != nil {
		return err
	}
	if !on {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(h.HomeRequests, 0o700); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(u.UID)+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RepairHome tidies up after a move that was cut off.  The old home
// folder is set aside only once the new copy is complete, and the new
// copy takes its place in one rename.  So if the new one is in place,
// the old one is deleted, as the move would have; if not, the old one
// goes back, and an unfinished copy is deleted.
func (h *Host) RepairHome(u User) (string, error) {
	parent, root, problem := h.homesDataset()
	if problem != "" || (u.Home != filepath.Join(h.HomeRoot, u.Name) && u.Home != filepath.Join(root, u.Name)) {
		return "", nil
	}
	children, err := childDatasets(parent)
	if err != nil {
		return "", err
	}
	ds, home := parent+"/"+u.Name, filepath.Join(root, u.Name)
	var did []string
	destroy := func(name string) error {
		p, _, err := datasetProps(name, "mountpoint")
		if err != nil {
			return err
		}
		if _, err := run("zfs", "destroy", name); err != nil {
			return err
		}
		// Its mount point, if left behind and empty, and not the home
		// folder's own.
		if mp := p["mountpoint"]; strings.HasPrefix(mp, "/") && filepath.Clean(mp) != home {
			os.Remove(mp)
		}
		return nil
	}
	for _, suffix := range moveAsideSuffixes {
		aside := ds + suffix
		if !children[aside] {
			continue
		}
		if children[ds] {
			if err := destroy(aside); err != nil {
				return strings.Join(did, "; "), err
			}
			did = append(did, "deleted the old copy "+aside)
			continue
		}
		// The move left at most an empty mount point at the home
		// folder's path.  Anything else came after it.
		if !vacant(home) {
			return strings.Join(did, "; "), fmt.Errorf("%s holds files, and %s seems to be the home folder from before a move that was cut off, so it's not clear which is the home folder", home, aside)
		}
		if _, err := run("zfs", "rename", aside, ds); err != nil {
			return strings.Join(did, "; "), err
		}
		children[ds] = true
		did = append(did, "put the home folder back from "+aside)
	}
	if folder := asideFolder(root, u.Name); exists(folder) {
		switch {
		case children[ds]:
			if err := removeTree(folder); err != nil {
				return strings.Join(did, "; "), err
			}
			did = append(did, "deleted the old copy "+folder)
		case vacant(home):
			os.Remove(home)
			if err := os.Rename(folder, home); err != nil {
				return strings.Join(did, "; "), err
			}
			did = append(did, "put the home folder back from "+folder)
		default:
			return strings.Join(did, "; "), fmt.Errorf("%s holds files, and %s seems to be the home folder from before a move that was cut off, so it's not clear which is the home folder", home, folder)
		}
	}
	for _, suffix := range moveCopySuffixes {
		if tmp := ds + suffix; children[tmp] {
			if err := destroy(tmp); err != nil {
				return strings.Join(did, "; "), err
			}
			did = append(did, "deleted the unfinished copy "+tmp)
		}
	}
	return strings.Join(did, "; "), nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// vacant says whether nothing is at path, or only an empty folder.
func vacant(path string) bool {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil || !st.IsDir() {
		return false
	}
	entries, err := os.ReadDir(path)
	return err == nil && len(entries) == 0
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
		aside = asideFolder(filepath.Dir(u.Home), u.Name)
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
