package system

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
)

// fakeHome is a home folder that is a file system of its own.  An
// encrypted one has a real key file, locked with few rounds so tests are
// quick.
type fakeHome struct {
	encrypted bool
	key       []byte
	keyFile   *homekey.File
	unlocked  bool
}

const fakeKeyIterations = 1000

// openKey opens an encrypted home folder's key with a password; f.mu is
// held.
func (f *Fake) openKey(name, password string) (*fakeHome, []byte, error) {
	fh := f.fsHomes[name]
	if fh == nil || !fh.encrypted {
		return nil, nil, errors.New("the home folder isn't encrypted")
	}
	key, err := fh.keyFile.Unlock(password)
	if errors.Is(err, homekey.ErrWrongPassword) {
		return nil, nil, &WrongPasswordError{Name: name}
	}
	return fh, key, err
}

func (f *Fake) HomeState(u User) (HomeState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("homestate", u.Name); err != nil {
		return HomeState{}, err
	}
	uid, requested := f.requests[u.Name]
	st := HomeState{Path: u.Home, Snapshots: []string{}, EncryptAtSignIn: requested && uid == u.UID}
	if u.Home != "/home/"+u.Name {
		st.Problem = fmt.Sprintf("only a home folder in /home named after its account can be, and %s's is %s", u.Name, u.Home)
		return st, nil
	}
	st.Parent = "zroot/home"
	if fh, ok := f.fsHomes[u.Name]; ok {
		st.Dataset = st.Parent + "/" + u.Name
		st.Encrypted = fh.encrypted
		st.Unlocked = fh.encrypted && fh.unlocked
		if fh.encrypted && fh.keyFile != nil && fh.keyFile.Recovery != nil {
			r := fh.keyFile.Recovery
			st.RecoveryKey, st.RecoveryKeyChecked, st.RecoveryKeyCheckDue = true, r.Checked, r.CheckDue(f.now())
		}
		st.Snapshots = f.homeSnapshots(u.Name)
		st.EncryptAtSignIn = st.EncryptAtSignIn && !fh.encrypted
	}
	return st, nil
}

func (f *Fake) SetEncryptAtSignIn(u User, on bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("request", u.Name); err != nil {
		return err
	}
	if on {
		f.requests[u.Name] = u.UID
	} else {
		delete(f.requests, u.Name)
	}
	return nil
}

func (f *Fake) RepairHome(u User) (string, error) {
	return "", nil
}

// homeSnapshots lists the snapshots of a home folder's file system; f.mu
// is held.
func (f *Fake) homeSnapshots(name string) []string {
	out := []string{}
	for s := range f.snapshots {
		if strings.HasPrefix(s, "zroot/home/"+name+"@") {
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out
}

func (f *Fake) HomeSpace(u User) (int64, int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.homeUsed, f.homeFree, nil
}

func (f *Fake) SignedIn(u User) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.signedIn[u.Name], nil
}

// readyToMove is Host.readyToMove; f.mu is held.
func (f *Fake) readyToMove(u User) error {
	if _, ok := f.acct.homes[u.Home]; !ok {
		return fmt.Errorf("%s doesn't exist", u.Home)
	}
	if len(f.homeSnapshots(u.Name)) > 0 {
		return errors.New("its file system has snapshots")
	}
	if f.signedIn[u.Name] {
		return &SignedInError{Name: u.Name}
	}
	return nil
}

func (f *Fake) EncryptHome(u User, password string, recoveryPublic []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fh := f.fsHomes[u.Name]; fh != nil && fh.encrypted {
		return nil
	}
	if err := f.readyToMove(u); err != nil {
		return err
	}
	if password == "" {
		return fmt.Errorf("%s has no password to lock the home folder's key with", u.Name)
	}
	if !f.passwordIs(u.Name, password) {
		return &WrongPasswordError{Name: u.Name}
	}
	if err := f.fail("encrypt", u.Name); err != nil {
		return err
	}
	key, err := homekey.NewKey()
	if err != nil {
		return err
	}
	kf, err := homekey.New(u.Name, key, password, fakeKeyIterations, recoveryPublic)
	if err != nil {
		return err
	}
	f.fsHomes[u.Name] = &fakeHome{encrypted: true, key: key, keyFile: kf}
	delete(f.requests, u.Name)
	return nil
}

func (f *Fake) DecryptHome(u User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh := f.fsHomes[u.Name]
	if fh == nil || !fh.encrypted {
		return nil
	}
	if !fh.unlocked {
		return ErrHomeLocked
	}
	if err := f.readyToMove(u); err != nil {
		return err
	}
	if err := f.fail("decrypt", u.Name); err != nil {
		return err
	}
	f.fsHomes[u.Name] = &fakeHome{}
	delete(f.requests, u.Name)
	return nil
}

func (f *Fake) UnlockHome(u User, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if fh := f.fsHomes[u.Name]; fh != nil && fh.encrypted && fh.unlocked {
		return nil
	}
	fh, key, err := f.openKey(u.Name, password)
	if err != nil {
		return err
	}
	if !bytes.Equal(key, fh.key) {
		return errors.New("the key file doesn't hold the home folder's key")
	}
	fh.unlocked = true
	return nil
}

func (f *Fake) RecoverHome(u User, recoveryKey, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := CheckPassword(password); err != nil {
		return err
	}
	fh := f.fsHomes[u.Name]
	if fh == nil || !fh.encrypted {
		return errors.New("the home folder isn't encrypted")
	}
	key, err := fh.keyFile.Recover(recoveryKey)
	if err != nil {
		return err
	}
	if err := f.fail("recover", u.Name); err != nil {
		return err
	}
	if err := fh.keyFile.SetPassword(key, password, fakeKeyIterations); err != nil {
		return err
	}
	f.acct.hashes[u.Name] = f.acct.hash(password)
	return nil
}

func (f *Fake) NewRecoveryKey(u User, password string, recoveryPublic []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh, key, err := f.openKey(u.Name, password)
	if err != nil {
		return err
	}
	if err := f.fail("recovery-key", u.Name); err != nil {
		return err
	}
	return fh.keyFile.SetRecovery(key, recoveryPublic)
}

func (f *Fake) CheckRecoveryKey(u User, recoveryKey string, at time.Time) error {
	return f.changeRecoveryLock(u, "check-recovery-key", func(k *homekey.File) error { return k.CheckRecovery(recoveryKey, at) })
}

func (f *Fake) SetRecoveryKeyChecked(u User, at time.Time) error {
	return f.changeRecoveryLock(u, "recovery-key-checked", func(k *homekey.File) error {
		k.Recovery.Checked = at.UTC().Truncate(time.Second)
		return nil
	})
}

func (f *Fake) changeRecoveryLock(u User, op string, change func(*homekey.File) error) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh := f.fsHomes[u.Name]
	switch {
	case fh == nil || !fh.encrypted:
		return errors.New("the home folder isn't encrypted")
	case fh.keyFile.Recovery == nil:
		return homekey.ErrNoRecoveryKey
	}
	if err := f.fail(op, u.Name); err != nil {
		return err
	}
	// Changed on a copy, so a wrong key changes nothing.
	k := *fh.keyFile
	r := *k.Recovery
	k.Recovery = &r
	if err := change(&k); err != nil {
		return err
	}
	*fh.keyFile = k
	return nil
}

func (f *Fake) LockHome(u User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh := f.fsHomes[u.Name]
	switch {
	case fh == nil || !fh.encrypted:
		return errors.New("the home folder isn't encrypted")
	case fh.unlocked && f.signedIn[u.Name]:
		return errors.New("the home folder is in use")
	}
	fh.unlocked = false
	return nil
}

// SetSignedIn says whether a person is signed in.
func (f *Fake) SetSignedIn(name string, in bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signedIn[name] = in
}

// SnapshotHome makes a person's home folder a file system of its own, if
// it isn't one, and snapshots it as zroot/home/NAME@snap.
func (f *Fake) SnapshotHome(name, snap string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fsHomes[name] == nil {
		f.fsHomes[name] = &fakeHome{}
	}
	full := "zroot/home/" + name + "@" + snap
	f.snapshots[full] = Snapshot{Name: full, Created: f.now().UTC().Truncate(time.Second)}
}

// SetHomeSpace sets what HomeSpace reports.
func (f *Fake) SetHomeSpace(used, free int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.homeUsed, f.homeFree = used, free
}

// HomeOpensWith reports whether a home folder is encrypted and its key
// opens with a password.
func (f *Fake) HomeOpensWith(name, password string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh, key, err := f.openKey(name, password)
	return err == nil && bytes.Equal(key, fh.key)
}

// HomeRecoversWith reports whether a home folder is encrypted and its
// key opens with a recovery key.
func (f *Fake) HomeRecoversWith(name, recoveryKey string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	fh := f.fsHomes[name]
	if fh == nil || !fh.encrypted {
		return false
	}
	key, err := fh.keyFile.Recover(recoveryKey)
	return err == nil && bytes.Equal(key, fh.key)
}
