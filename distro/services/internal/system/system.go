// Package system is the boundary between the services and the operating
// system.  Host talks to a real FreeBSD system through its standard
// tools; Fake keeps everything in memory for tests and demonstrations.
package system

import "time"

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
}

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
