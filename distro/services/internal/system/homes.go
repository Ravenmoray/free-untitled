package system

import (
	"bufio"
	"errors"
	"strings"
	"time"
)

// Home folder encryption.  An encrypted home folder is a ZFS file system
// of its own, named after its owner under the file system that holds home
// folders (zroot/home/ada for /home/ada), and encrypted with a random key
// of its own.  That key is kept in the account's key file, beside the
// home folders (/home/.keys/ada), locked with its owner's password and
// with a recovery key that is shown to them once; see homekey.  When they
// sign in with the password, pam_ut_home opens the key and pam_zfs_key
// unlocks the home folder with it, and locks it when they sign out; see
// /etc/pam.d/system.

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
	// with a new key, puts it in the old one's place, deletes the
	// unencrypted copy and locks the new one.  The key file keeps the
	// key locked with the person's password and sealed to the recovery
	// key whose public half is recoveryPublic.  The person must not be
	// signed in, and a home folder that is a file system must have no
	// snapshots.  A password that isn't the person's gives a
	// WrongPasswordError.
	EncryptHome(u User, password string, recoveryPublic []byte) error
	// DecryptHome copies an unlocked, encrypted home folder into a new
	// file system that isn't encrypted, puts it in the encrypted one's
	// place and deletes that, and the key file.  The same conditions
	// apply.
	DecryptHome(u User) error
	// UnlockHome opens an encrypted home folder's key with its owner's
	// password, loads it and mounts the home folder.
	UnlockHome(u User, password string) error
	// RecoverHome opens an encrypted home folder's key with its recovery
	// key and locks it with a new password, which becomes the account's
	// password too.  The recovery key keeps working.  A recovery key
	// that isn't the home folder's gives homekey.ErrWrongRecoveryKey,
	// and one mistyped a *homekey.FormatError.
	RecoverHome(u User, recoveryKey, password string) error
	// NewRecoveryKey seals an encrypted home folder's key to a new
	// recovery key, whose public half is recoveryPublic, given the
	// password the key opens with.  The old recovery key stops opening
	// it.
	NewRecoveryKey(u User, password string, recoveryPublic []byte) error
	// CheckRecoveryKey records that recoveryKey, typed in in full,
	// opens an encrypted home folder's key, at the time given.  A wrong
	// one gives the errors RecoverHome does.
	CheckRecoveryKey(u User, recoveryKey string, at time.Time) error
	// SetRecoveryKeyChecked sets when the recovery key was last
	// checked, or, with the zero time, that it hasn't been, as undoing
	// a check does.
	SetRecoveryKeyChecked(u User, at time.Time) error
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
	// RecoveryKey is true when an encrypted home folder's key also opens
	// with a recovery key.
	RecoveryKey bool `json:"has_recovery_key"`
	// RecoveryKeyChecked is when its owner last showed they have the
	// recovery key, if they have; see homekey.RecoveryLock.
	RecoveryKeyChecked time.Time `json:"recovery_key_checked,omitzero"`
	// RecoveryKeyCheckDue is true when the recovery key is to be
	// checked by now: see homekey.RecoveryLock.CheckDue.
	RecoveryKeyCheckDue bool `json:"recovery_key_check_due,omitempty"`
	// EncryptAtSignIn is true when a home folder that isn't encrypted
	// is to be encrypted when its owner next signs in.
	EncryptAtSignIn bool `json:"encrypt_at_sign_in,omitempty"`
	// Problem says why encryption can't be turned on or off for this
	// home folder, if it can't, such as "/home isn't on ZFS".
	Problem string `json:"problem,omitempty"`
}

// ErrHomeLocked is returned when a locked home folder has to be unlocked
// first.
var ErrHomeLocked = errors.New("the home folder is locked")

// ErrCurrentPasswordNeeded is returned when an account's password is
// changed without the current one, and its home folder is encrypted: its
// key opens with the current password, and is locked with the new one.
var ErrCurrentPasswordNeeded = errors.New("the home folder's key opens with the current password, which is needed too")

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
