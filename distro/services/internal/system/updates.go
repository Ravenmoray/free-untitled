package system

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// Updates finds and installs software updates.  The system is updated
// in a copy of itself, a ZFS boot environment, which the computer starts
// from the next restart on.  The copy it ran before stays, so going back
// is a matter of starting that one again.
type Updates interface {
	// BootEnvs lists the boot environments, oldest first.
	BootEnvs() ([]BootEnv, error)
	// CreateBootEnv copies the running system into a new boot
	// environment.
	CreateBootEnv(name string) error
	// UpgradeBootEnv installs every available update into a boot
	// environment that isn't running.
	UpgradeBootEnv(name string) error
	// ActivateBootEnv makes the computer start a boot environment from
	// the next restart on.
	ActivateBootEnv(name string) error
	// DestroyBootEnv deletes a boot environment that isn't running.
	DestroyBootEnv(name string) error
	// AvailableUpdates lists installed packages that have newer
	// versions in the configured repositories, after refreshing the
	// repositories' catalogues if refresh is set.
	AvailableUpdates(refresh bool) ([]PackageUpdate, error)
}

// BootEnv is a boot environment: a copy of the system the computer can
// start.
type BootEnv struct {
	Name    string    `json:"name"`
	Running bool      `json:"running"` // the system running now
	Next    bool      `json:"next"`    // starts at the next restart
	Created time.Time `json:"created"`
	Space   string    `json:"space,omitempty"` // as bectl shows it, such as 1.2G
}

// PackageUpdate is an installed package with a newer version available.
type PackageUpdate struct {
	Name      string `json:"name"`
	Installed string `json:"installed"`
	Available string `json:"available"`
}

// ErrNoPackages means pkg(8) isn't set up, so nothing can be updated.
var ErrNoPackages = errors.New("the package manager isn't set up")

// ErrNoBootEnvs means the system doesn't run from a ZFS boot
// environment, so it can't be updated in a copy.
var ErrNoBootEnvs = errors.New("the system doesn't run from a ZFS boot environment")

// parseBectlList reads "bectl list -H": a tab between the fields name,
// active flags (N running now, R next restart, T next restart only),
// mount point, space and creation time.
func parseBectlList(out string, loc *time.Location) []BootEnv {
	var list []BootEnv
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 5 || f[0] == "" {
			continue
		}
		be := BootEnv{
			Name:    f[0],
			Running: strings.Contains(f[1], "N"),
			Next:    strings.Contains(f[1], "R"),
		}
		if f[3] != "-" {
			be.Space = f[3]
		}
		if t, err := time.ParseInLocation("2006-01-02 15:04", strings.TrimSpace(f[4]), loc); err == nil {
			be.Created = t
		}
		list = append(list, be)
	}
	return list
}

// pkgVersionLine is a line of "pkg version -v -R": the package's name
// and version, a status (< for an older version than the repository's),
// and words such as "needs updating (remote has 8.11.0)".
var pkgVersionLine = regexp.MustCompile(`^(\S+)-([^-\s]+)\s+([<=>?!*])\s*(.*)$`)
var remoteHas = regexp.MustCompile(`remote has ([^)\s]+)\)`)

// parsePkgVersion picks the packages with updates out of
// "pkg version -v -R" output.
func parsePkgVersion(out string) []PackageUpdate {
	var list []PackageUpdate
	for _, line := range strings.Split(out, "\n") {
		m := pkgVersionLine.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil || m[3] != "<" {
			continue
		}
		u := PackageUpdate{Name: m[1], Installed: m[2]}
		if r := remoteHas.FindStringSubmatch(m[4]); r != nil {
			u.Available = r[1]
		}
		list = append(list, u)
	}
	return list
}
