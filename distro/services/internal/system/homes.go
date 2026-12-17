package system

import (
	"bufio"
	"errors"
	"strings"
)

// Home folder encryption.  An encrypted home folder is a ZFS file system
// of its own, named after its owner under the file system that holds home
// folders (zroot/home/ada for /home/ada), and encrypted with its owner's
// password.  pam_zfs_key unlocks it when they sign in with the password
// and locks it when they sign out; see /etc/pam.d/system.

// Homes is the part of System that encrypts people's home folders.
type Homes interface {
	// HomeState says how a person's home folder is kept.
	HomeState(u User) (HomeState, error)
	// HomeSpace returns how much space a home folder's files take, and
	// how much is free where home folders are kept.
	HomeSpace(u User) (used, free int64, err error)
	// SignedIn reports whether a person is signed in or has programs
	// running.
	SignedIn(u User) (bool, error)
	// EncryptHome copies a home folder into a new file system encrypted
	// with the person's password, puts it in the old one's place,
	// deletes the unencrypted copy and locks the new one.  The person
	// must not be signed in, and a home folder that is a file system
	// must have no snapshots.  A password that isn't the person's gives
	// a WrongPasswordError.
	EncryptHome(u User, password string) error
	// DecryptHome copies an unlocked, encrypted home folder into a new
	// file system that isn't encrypted, puts it in the encrypted one's
	// place and deletes that.  The same conditions apply.
	DecryptHome(u User) error
	// UnlockHome loads an encrypted home folder's key and mounts it.
	UnlockHome(u User, password string) error
	// LockHome unmounts an encrypted home folder and unloads its key.
	LockHome(u User) error
	// SetEncryptAtSignIn asks for a home folder to be encrypted when
	// its owner next signs in, or stops asking.  EncryptHome and
	// DecryptHome stop asking too.
	SetEncryptAtSignIn(u User, on bool) error
	// RepairHome finishes or undoes a move into or out of encryption
	// that was cut off, such as by a power cut, and says what it did.
	// It does nothing, and returns "", when there's nothing to repair.
	RepairHome(u User) (string, error)
}

// HomeState is how a person's home folder is kept.  Its lists are empty
// rather than nil.
type HomeState struct {
	Path string `json:"path"`
	// Parent is the ZFS file system that holds home folders.
	Parent string `json:"parent,omitempty"`
	// Dataset is the home folder's own file system, if it has one.
	Dataset string `json:"dataset,omitempty"`
	// Encrypted is true when that file system is encrypted.
	Encrypted bool `json:"encrypted"`
	// Unlocked is true when its key is loaded and it is mounted, so
	// its files can be read.
	Unlocked bool `json:"unlocked"`
	// Snapshots are the file system's own snapshots.
	Snapshots []string `json:"snapshots"`
	// EncryptAtSignIn is true when a home folder that isn't encrypted
	// is to be encrypted when its owner next signs in.
	EncryptAtSignIn bool `json:"encrypt_at_sign_in,omitempty"`
	// Problem says why encryption can't be turned on or off for this
	// home folder, if it can't, such as "/home isn't on ZFS".
	Problem string `json:"problem,omitempty"`
}

// MinKeyPassword is the length of the shortest password ZFS takes as a
// key.
const MinKeyPassword = 8

// ErrHomeLocked is returned when a locked home folder has to be unlocked
// first.
var ErrHomeLocked = errors.New("the home folder is locked")

// WrongPasswordError is returned when a password isn't the account's,
// or doesn't open its home folder.
type WrongPasswordError struct{ Name string }

func (e *WrongPasswordError) Error() string { return "that isn't " + e.Name + "'s password" }

// SignedInError is returned when a home folder can't be changed because
// its owner is using it.
type SignedInError struct{ Name string }

func (e *SignedInError) Error() string {
	return e.Name + " is signed in or has programs running, so the home folder is in use"
}

// parseProps reads "zfs get -H -p -o property,value" output.
func parseProps(out string) map[string]string {
	props := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "\t"); ok {
			props[k] = v
		}
	}
	return props
}
