// Package system is the boundary between the services and the operating
// system.  Host talks to a real FreeBSD system through its standard
// tools; Fake keeps everything in memory for tests and demonstrations.
package system

import (
	"errors"
	"time"
)

// System is everything the services need from the operating system.
type System interface {
	// RCGet returns a variable's value in /etc/rc.conf and whether it is
	// set there at all (defaults from /etc/defaults/rc.conf don't count).
	RCGet(name string) (value string, set bool, err error)
	RCSet(name, value string) error
	RCUnset(name string) error

	Hostname() (string, error)
	SetHostname(name string) error

	// Services lists the names of all rc.d services.
	Services() ([]string, error)
	// ServiceRCVar returns the rc.conf variable that enables a service,
	// such as sshd_enable, or "" if it has none.
	ServiceRCVar(name string) (string, error)
	// ServiceRunning reports whether a service is running.  It returns
	// ErrNoStatus for a startup task, such as netif, which runs once and
	// doesn't keep running.
	ServiceRunning(name string) (bool, error)
	StartService(name string) error
	StopService(name string) error

	// DatasetFor returns the ZFS dataset that holds a path.
	DatasetFor(path string) (string, error)
	// Snapshots lists a dataset's own snapshots, oldest first.
	Snapshots(dataset string) ([]Snapshot, error)
	// CreateSnapshot snapshots a dataset and its children; name is
	// dataset@snapname.
	CreateSnapshot(name, label string) error
	// DestroySnapshot destroys a snapshot and its children's.
	DestroySnapshot(name string) error

	Info() (Info, error)
	// DiskEncryption says how the disks are encrypted.
	DiskEncryption() (Encryption, error)

	Users
	Homes
	Network
	Updates
	Region
	CrashDumps
	SSHKeys
}

// Users is the part of System that manages login accounts.
type Users interface {
	// Users lists every account in /etc/passwd, system ones included.
	Users() ([]User, error)
	// AddUser creates an account, locked until it has a password.  If
	// the home folder exists it is kept as it is, and so are the mail
	// and crontab RemoveUser set aside for the same name and user ID;
	// otherwise a new home folder is made.
	AddUser(u User) error
	// UpdateUser changes an account's full name and shell.
	UpdateUser(u User) error
	// RemoveUser deletes an account but keeps its home folder.  Its
	// mail and crontab, which pw(8) would delete, are set aside so the
	// account can be restored.
	RemoveUser(name string) error
	// NextIDs returns the user and group IDs a new account should get.
	NextIDs() (uid, gid int, err error)

	// GroupMembers lists a group's extra members (not those for whom it
	// is the primary group).
	GroupMembers(group string) ([]string, error)
	// MemberOf lists the groups a user is an extra member of.
	MemberOf(user string) ([]string, error)
	AddToGroup(group, user string) error
	RemoveFromGroup(group, user string) error

	// Password says how an account signs in: "" if there's no account,
	// "locked", "none" for an empty password, or "fp:" and a short
	// fingerprint of the password hash.  The fingerprint is a hash of
	// the salted hash: it identifies a password without revealing it.
	Password(name string) (string, error)
	// SetPassword sets a new password.  If the account's home folder is
	// encrypted, its key is locked with the new password too, which needs
	// current, the password it opens with now, or gives
	// ErrCurrentPasswordNeeded; a wrong one gives a WrongPasswordError.
	// If either fails, both stay as they were.  current isn't used
	// otherwise.
	SetPassword(name, password, current string) error
	// LockPassword stops an account signing in with a password, and
	// sets the old password hash aside, so RestorePassword can put it
	// back.
	LockPassword(name string) error
	// RestorePassword puts back a password hash LockPassword set aside.
	RestorePassword(name, fingerprint string) error

	// Home reports whether a home folder exists and who owns it, even
	// while it's encrypted and locked.
	Home(path string) (exists bool, uid, gid int, err error)
	// RemoveHome deletes a home folder and everything in it.  It only
	// deletes a real folder directly under /home whose owner is a
	// person's user ID that no account has any more.  A home folder
	// that is a file system of its own is destroyed with its snapshots.
	RemoveHome(path string) error

	// Shells lists the login shells in /etc/shells.
	Shells() ([]string, error)
}

// User is a login account.
type User struct {
	Name     string `json:"name"`
	UID      int    `json:"uid"`
	GID      int    `json:"gid"`
	FullName string `json:"full_name"`
	Home     string `json:"home"`
	Shell    string `json:"shell"`
}

// Person reports whether an account belongs to a person rather than to
// the system.  FreeBSD gives people IDs from 1000 up; 65534 is nobody.
func (u User) Person() bool {
	return u.UID >= 1000 && u.UID < 65534
}

// AdminGroup is the group whose members are administrators: only they
// may run commands as root, with doas(1) (see /etc/doas.conf) or su(1).
const AdminGroup = "wheel"

// Snapshot is a ZFS snapshot.
type Snapshot struct {
	Name    string    `json:"name"` // dataset@snapname
	Label   string    `json:"label,omitempty"`
	Created time.Time `json:"created"`
	Used    int64     `json:"used_bytes"`
}

// Info describes the running system.
type Info struct {
	Name           string        `json:"name"`    // PRETTY_NAME from os-release
	Version        string        `json:"version"` // distribution version
	FreeBSDVersion string        `json:"freebsd_version"`
	Kernel         string        `json:"kernel"`
	Hostname       string        `json:"hostname"`
	Machine        string        `json:"machine"`
	Uptime         time.Duration `json:"uptime_ns"`
}

// ErrNoStatus means a service is a startup task: its script runs once
// when the computer starts and has no process to check on.
var ErrNoStatus = errors.New("the service runs once at startup and has no status")
