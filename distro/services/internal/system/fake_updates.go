package system

import (
	"fmt"
	"maps"
	"slices"
	"sort"
	"time"
)

// The fake runs from the boot environment "default", with three
// packages, two of which have updates.
type fakeUpdates struct {
	envs    []*fakeBootEnv
	running string
	next    string
	repo    map[string]string // package -> newest version
}

type fakeBootEnv struct {
	name    string
	created time.Time
	pkgs    map[string]string // package -> installed version
}

func newFakeUpdates() fakeUpdates {
	return fakeUpdates{
		envs: []*fakeBootEnv{{
			name:    "default",
			created: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC),
			pkgs:    map[string]string{"pkg": "2.4.2", "curl": "8.10.1", "git": "2.47.0"},
		}},
		running: "default",
		next:    "default",
		repo:    map[string]string{"pkg": "2.4.2", "curl": "8.11.0", "git": "2.47.1"},
	}
}

func (u *fakeUpdates) env(name string) *fakeBootEnv {
	for _, e := range u.envs {
		if e.name == name {
			return e
		}
	}
	return nil
}

func (f *Fake) BootEnvs() ([]BootEnv, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var list []BootEnv
	for _, e := range f.upd.envs {
		list = append(list, BootEnv{Name: e.name, Created: e.created,
			Running: e.name == f.upd.running, Next: e.name == f.upd.next, Space: "1.2G"})
	}
	return list, nil
}

func (f *Fake) CreateBootEnv(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("bectl-create", name); err != nil {
		return err
	}
	if f.upd.env(name) != nil {
		return fmt.Errorf("bectl create: boot environment %s already exists", name)
	}
	f.upd.envs = append(f.upd.envs, &fakeBootEnv{name: name, created: f.now(),
		pkgs: maps.Clone(f.upd.env(f.upd.running).pkgs)})
	return nil
}

func (f *Fake) UpgradeBootEnv(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("pkg-upgrade", name); err != nil {
		return err
	}
	e := f.upd.env(name)
	if e == nil || name == f.upd.running {
		return fmt.Errorf("can't upgrade boot environment %s", name)
	}
	for p := range e.pkgs {
		if v, ok := f.upd.repo[p]; ok {
			e.pkgs[p] = v
		}
	}
	return nil
}

func (f *Fake) ActivateBootEnv(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("bectl-activate", name); err != nil {
		return err
	}
	if f.upd.env(name) == nil {
		return fmt.Errorf("bectl activate: boot environment %s does not exist", name)
	}
	f.upd.next = name
	return nil
}

func (f *Fake) DestroyBootEnv(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("bectl-destroy", name); err != nil {
		return err
	}
	if name == f.upd.running || name == f.upd.next {
		return fmt.Errorf("bectl destroy: cannot destroy active boot environment")
	}
	n := len(f.upd.envs)
	f.upd.envs = slices.DeleteFunc(f.upd.envs, func(e *fakeBootEnv) bool { return e.name == name })
	if len(f.upd.envs) == n {
		return fmt.Errorf("bectl destroy: boot environment %s does not exist", name)
	}
	return nil
}

func (f *Fake) AvailableUpdates(refresh bool) ([]PackageUpdate, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if refresh {
		if err := f.fail("pkg-update", ""); err != nil {
			return nil, err
		}
	}
	var list []PackageUpdate
	for p, v := range f.upd.env(f.upd.running).pkgs {
		if nv, ok := f.upd.repo[p]; ok && nv != v {
			list = append(list, PackageUpdate{Name: p, Installed: v, Available: nv})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list, nil
}

// Restart starts the boot environment chosen for the next restart, as
// rebooting does.
func (f *Fake) Restart() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upd.running = f.upd.next
}

// PackageVersion returns a package's version in a boot environment.
func (f *Fake) PackageVersion(env, pkg string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if e := f.upd.env(env); e != nil {
		return e.pkgs[pkg]
	}
	return ""
}

// Publish makes a newer version of a package available.
func (f *Fake) Publish(pkg, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upd.repo[pkg] = version
}
