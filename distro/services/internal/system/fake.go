package system

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory system for tests and demonstrations.  It behaves
// like a small FreeBSD machine with a few services and a ZFS pool.
type Fake struct {
	mu           sync.Mutex
	rc           map[string]string
	hostname     string
	rcvars       map[string]string // service -> enable variable
	running      map[string]bool
	snapshots    map[string]Snapshot
	acct         fakeAccounts
	net          fakeNet
	upd          fakeUpdates
	enc          *Encryption
	fsHomes      map[string]*fakeHome // account name -> its home folder's file system
	signedIn     map[string]bool
	region       fakeRegion
	dumpKey      string // the key crash dumps are encrypted to; "" when off
	sshKeys      map[string][]string
	sshHomeFiles map[string]string
	requests     map[string]int // account name -> user ID, to encrypt at sign-in
	homeUsed     int64
	homeFree     int64
	// Fail makes the named operation fail, to test rollback.
	Fail map[string]error
	now  func() time.Time
}

// NewFake returns a fake system with sshd, ntpd, cron and syslogd; two
// accounts, root and an administrator called ada; and wired and Wi-Fi
// networking.
func NewFake() *Fake {
	rc := map[string]string{"hostname": "untitled", "syslogd_enable": "YES", "cron_enable": "YES", "netif_enable": "YES"}
	for k, v := range fakeRC {
		rc[k] = v
	}
	return &Fake{
		rc:       rc,
		hostname: "untitled",
		rcvars: map[string]string{
			"sshd": "sshd_enable", "ntpd": "ntpd_enable",
			"cron": "cron_enable", "syslogd": "syslogd_enable",
			// Startup tasks: they run once and have no status.
			"motd": "update_motd", "netif": "netif_enable",
			// Like FreeBSD's: no enable setting, and it needs an
			// interface to say whether it's running.
			"dhclient": "",
		},
		running:      map[string]bool{"cron": true, "syslogd": true},
		snapshots:    map[string]Snapshot{},
		acct:         newFakeAccounts(),
		net:          newFakeNet(),
		upd:          newFakeUpdates(),
		fsHomes:      map[string]*fakeHome{},
		signedIn:     map[string]bool{},
		requests:     map[string]int{},
		homeUsed:     1 << 20,
		homeFree:     10 << 30,
		Fail:         map[string]error{},
		sshKeys:      map[string][]string{},
		sshHomeFiles: map[string]string{},
		now:          time.Now,
	}
}

func (f *Fake) fail(op, target string) error {
	if err, ok := f.Fail[op+" "+target]; ok {
		return err
	}
	return f.Fail[op]
}

func (f *Fake) RCGet(name string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.rc[name]
	return v, ok, nil
}

func (f *Fake) RCSet(name, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("rcset", name); err != nil {
		return err
	}
	f.rc[name] = value
	return nil
}

func (f *Fake) RCUnset(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("rcunset", name); err != nil {
		return err
	}
	delete(f.rc, name)
	return nil
}

func (f *Fake) Hostname() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hostname, nil
}

func (f *Fake) SetHostname(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("hostname", name); err != nil {
		return err
	}
	f.hostname = name
	return nil
}

func (f *Fake) Services() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var names []string
	for n := range f.rcvars {
		names = append(names, n)
	}
	sort.Strings(names)
	return names, nil
}

func (f *Fake) ServiceRCVar(name string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.rcvars[name]
	if !ok {
		return "", fmt.Errorf("service: %s does not exist", name)
	}
	return v, nil
}

var errNoInterface = fmt.Errorf("/etc/rc.d/dhclient: ERROR: /etc/rc.d/dhclient: no interface specified")

// fakeTasks are the fake's startup tasks.
var fakeTasks = map[string]bool{"motd": true, "netif": true}

func (f *Fake) ServiceRunning(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name == "dhclient" {
		return false, errNoInterface
	}
	if err := f.fail("status", name); err != nil {
		return false, err
	}
	if fakeTasks[name] {
		return false, ErrNoStatus
	}
	return f.running[name], nil
}

func (f *Fake) StartService(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("start", name); err != nil {
		return err
	}
	f.running[name] = true
	return nil
}

func (f *Fake) StopService(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("stop", name); err != nil {
		return err
	}
	f.running[name] = false
	return nil
}

func (f *Fake) DatasetFor(path string) (string, error) {
	if path == "/home" || strings.HasPrefix(path, "/home/") {
		return "zroot/home", nil
	}
	return "zroot/ROOT/default", nil
}

func (f *Fake) Snapshots(dataset string) ([]Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Snapshot
	for name, s := range f.snapshots {
		if strings.HasPrefix(name, dataset+"@") {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *Fake) CreateSnapshot(name, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("snapshot", name); err != nil {
		return err
	}
	if _, ok := f.snapshots[name]; ok {
		return fmt.Errorf("zfs: snapshot %s already exists", name)
	}
	f.snapshots[name] = Snapshot{Name: name, Label: label, Created: f.now().UTC().Truncate(time.Second)}
	return nil
}

func (f *Fake) DestroySnapshot(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("destroy", name); err != nil {
		return err
	}
	if _, ok := f.snapshots[name]; !ok {
		return fmt.Errorf("zfs: could not find snapshot %s", name)
	}
	delete(f.snapshots, name)
	return nil
}

func (f *Fake) Info() (Info, error) {
	host, _ := f.Hostname()
	return Info{
		Name:           "Untitled 0.1 (FreeBSD 15.2-RELEASE)",
		Version:        "0.1",
		FreeBSDVersion: "15.2-RELEASE",
		Kernel:         "15.2-RELEASE",
		Hostname:       host,
		Machine:        "amd64",
		Uptime:         42 * time.Minute,
	}, nil
}

// SetClock has the fake tell the time with now, so tests can move it on.
func (f *Fake) SetClock(now func() time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = now
}
