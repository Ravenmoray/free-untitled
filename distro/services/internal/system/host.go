package system

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Host is a real FreeBSD system, driven through its standard tools so
// that changes behave exactly as if an administrator made them by hand.
type Host struct {
	// RCConf is the file rc variables are read from and written to.
	RCConf string
	// Etc holds passwd, master.passwd, group and shells.
	Etc string
	// HomeRoot is where people's home folders are.
	HomeRoot string
	// CronTabs and MailDir hold files pw(8) deletes with an account.
	CronTabs, MailDir string
	// Stash keeps what a deleted account needs to be restored: its
	// crontab, mail and password hash.  Only root may read it.
	Stash string
	// ResolvConf is generated from ResolvconfConf by resolvconf(8).
	ResolvConf, ResolvconfConf string
	// WPAConf is wpa_supplicant's list of known Wi-Fi networks.
	WPAConf string
	// WifiState keeps forgotten Wi-Fi passwords, so forgetting a
	// network can be undone, and the key that fingerprints them.
	WifiState string
	// RCDirs hold rc scripts: the base system's, then local_startup's.
	RCDirs []string
	// HomeRequests holds a file for each account whose home folder is
	// to be encrypted at its next sign-in, named after the account and
	// holding its user ID.
	HomeRequests string
	// HomeKeys holds the key file of each encrypted home folder, named
	// after its account.  It's beside the home folders, on their file
	// system, so it goes with them and not with a version of the system.
	HomeKeys string
	// Region locates the time zone, keyboard and setup settings.
	Region regionPaths
	// DumpKey is the public key crash dumps are encrypted to, when
	// they're on.
	DumpKey string
	// SSHKeysDir holds each account's SSH keys.
	SSHKeysDir string
	// SSHHomeKeysDir holds a link to the authorized_keys file in the
	// home folder of each account that has sshd read it.
	SSHHomeKeysDir string
}

// NewHost returns the running system.
func NewHost() *Host {
	return &Host{
		RCConf:   "/etc/rc.conf",
		Etc:      "/etc",
		HomeRoot: "/home",
		CronTabs: "/var/cron/tabs",
		MailDir:  "/var/mail",
		Stash:    "/var/db/utd/accounts",

		ResolvConf:     "/etc/resolv.conf",
		ResolvconfConf: "/etc/resolvconf.conf",
		WPAConf:        "/etc/wpa_supplicant.conf",
		WifiState:      "/var/db/utd/wifi",
		RCDirs:         []string{"/etc/rc.d", "/usr/local/etc/rc.d"},
		HomeRequests:   "/var/db/utd/encrypt-at-sign-in",
		HomeKeys:       "/home/.keys",
		Region:         defaultRegionPaths(),
		DumpKey:        "/etc/dumpon/public-key.pem",
		SSHKeysDir:     "/etc/ssh/keys",
		SSHHomeKeysDir: "/etc/ssh/home-keys",
	}
}

// run runs a command and returns its standard output.  On failure the
// error includes what the command printed on standard error.
func run(name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		if msg == "" {
			msg = err.Error()
		}
		return stdout.String(), &CommandError{Command: name, Err: err, Message: msg}
	}
	return stdout.String(), nil
}

// CommandError is a failed system command.
type CommandError struct {
	Command string
	Err     error
	Message string
}

func (e *CommandError) Error() string { return e.Command + ": " + e.Message }
func (e *CommandError) Unwrap() error { return e.Err }

func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

// sysrcGet, sysrcSet and sysrcUnset edit a variable in a shell-style
// configuration file such as rc.conf.
func sysrcGet(file, name string) (string, bool, error) {
	// sysrc -n prints the value; it exits 1 when the variable is set
	// neither in the file nor in /etc/defaults/rc.conf, and -q keeps
	// that quiet.
	out, err := run("sysrc", "-f", file, "-n", "-q", "--", name)
	if err != nil {
		if exitCode(err) == 1 {
			return "", false, nil
		}
		return "", false, err
	}
	return strings.TrimSuffix(out, "\n"), true, nil
}

func sysrcSet(file, name, value string) error {
	_, err := run("sysrc", "-f", file, "--", name+"="+value)
	return err
}

func sysrcUnset(file, name string) error {
	_, err := run("sysrc", "-f", file, "-x", "--", name)
	return err
}

func (h *Host) RCGet(name string) (string, bool, error) { return sysrcGet(h.RCConf, name) }
func (h *Host) RCSet(name, value string) error          { return sysrcSet(h.RCConf, name, value) }
func (h *Host) RCUnset(name string) error               { return sysrcUnset(h.RCConf, name) }

func (h *Host) Hostname() (string, error) {
	return os.Hostname()
}

func (h *Host) SetHostname(name string) error {
	_, err := run("hostname", name)
	return err
}

func (h *Host) Services() ([]string, error) {
	out, err := run("service", "-l")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, f := range strings.Fields(out) {
		names = append(names, f)
	}
	return names, nil
}

var rcvarLine = regexp.MustCompile(`^([A-Za-z0-9_]+)=`)

// ServiceRCVar reads the script's name= and rcvar= lines, as service -e
// does, rather than run it: listing every service runs this for each
// one.  It asks the script only when the lines don't say.
func (h *Host) ServiceRCVar(name string) (string, error) {
	for _, dir := range h.RCDirs {
		if v, ok := scriptRCVar(filepath.Join(dir, name)); ok {
			return v, nil
		}
	}
	return askRCVar(name)
}

var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// scriptRCVar finds an rc script's enable variable from its top-level
// name= and rcvar= lines.  ok is false when the script isn't there or
// sets rcvar some other way, such as inside a function.
func scriptRCVar(path string) (rcvar string, ok bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	var name string
	found, nested := false, false
	for _, line := range strings.Split(string(b), "\n") {
		if v, isName := strings.CutPrefix(line, "name="); isName && name == "" {
			name = shellValue(v)
		} else if v, isVar := strings.CutPrefix(line, "rcvar="); isVar {
			rcvar, found = shellValue(v), true
		} else if strings.HasPrefix(strings.TrimSpace(line), "rcvar=") {
			nested = true
		}
	}
	if !found {
		// No enable setting, unless one is set further in.
		return "", !nested
	}
	if name != "" && shellName.MatchString(name) {
		rcvar = strings.NewReplacer("${name}", name, "$name", name).Replace(rcvar)
	}
	if rcvar != "" && !shellName.MatchString(rcvar) {
		return "", false
	}
	return rcvar, true
}

// shellValue is the value of a simple shell assignment: quotes taken
// off, and a trailing comment dropped.
func shellValue(v string) string {
	if len(v) > 0 && (v[0] == '"' || v[0] == '\'') {
		if end := strings.IndexByte(v[1:], v[0]); end >= 0 {
			return v[1 : end+1]
		}
		return v
	}
	if i := strings.IndexAny(v, " \t;#"); i >= 0 {
		v = v[:i]
	}
	return v
}

func askRCVar(name string) (string, error) {
	// "service NAME rcvar" prints, for example:
	//   # sshd
	//   #
	//   sshd_enable="NO"
	//   #   (default: "")
	out, err := run("service", name, "rcvar")
	if err != nil {
		return "", err
	}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		if m := rcvarLine.FindStringSubmatch(sc.Text()); m != nil {
			return m[1], nil
		}
	}
	return "", nil
}

func (h *Host) ServiceRunning(name string) (bool, error) {
	// "onestatus" works whether or not the service is enabled.  It exits
	// 0 when the service is running and 1 when it isn't.
	_, err := run("service", name, "onestatus")
	if err == nil {
		return true, nil
	}
	var ce *CommandError
	if errors.As(err, &ce) && noStatus(ce.Message) {
		return false, ErrNoStatus
	}
	if exitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// noStatus reports whether an rc script's error says it has no status
// command.  rc.subr only offers status for scripts that run a process;
// for the others it says the directive is unknown and prints its usage,
// and also exits 1.
func noStatus(stderr string) bool {
	return strings.Contains(stderr, "unknown directive 'status'")
}

func (h *Host) StartService(name string) error {
	_, err := run("service", name, "onestart")
	return err
}

func (h *Host) StopService(name string) error {
	_, err := run("service", name, "onestop")
	return err
}

func (h *Host) DatasetFor(path string) (string, error) {
	out, err := run("zfs", "list", "-H", "-o", "name", path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

// labelProperty is the ZFS user property that holds a snapshot's label.
const labelProperty = "ut:label"

func (h *Host) Snapshots(dataset string) ([]Snapshot, error) {
	out, err := run("zfs", "list", "-H", "-p", "-t", "snapshot", "-d", "1",
		"-s", "creation", "-o", "name,creation,used,"+labelProperty, dataset)
	if err != nil {
		return nil, err
	}
	var snaps []Snapshot
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 4 {
			continue
		}
		created, _ := strconv.ParseInt(f[1], 10, 64)
		used, _ := strconv.ParseInt(f[2], 10, 64)
		label := f[3]
		if label == "-" {
			label = ""
		}
		snaps = append(snaps, Snapshot{Name: f[0], Label: label, Created: time.Unix(created, 0).UTC(), Used: used})
	}
	return snaps, nil
}

func (h *Host) CreateSnapshot(name, label string) error {
	args := []string{"snapshot", "-r"}
	if label != "" {
		args = append(args, "-o", labelProperty+"="+label)
	}
	_, err := run("zfs", append(args, name)...)
	return err
}

func (h *Host) DestroySnapshot(name string) error {
	if !strings.Contains(name, "@") {
		// Never let a bad name destroy a dataset instead.
		return fmt.Errorf("%q is not a snapshot name", name)
	}
	_, err := run("zfs", "destroy", "-r", name)
	return err
}

func (h *Host) Info() (Info, error) {
	var info Info
	for _, path := range []string{"/var/run/os-release", "/etc/os-release"} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		vars := parseOSRelease(b)
		info.Name, info.Version = vars["PRETTY_NAME"], vars["VERSION_ID"]
		break
	}
	if v, err := run("freebsd-version", "-u"); err == nil {
		info.FreeBSDVersion = strings.TrimSpace(v)
	}
	if v, err := run("uname", "-r"); err == nil {
		info.Kernel = strings.TrimSpace(v)
	}
	if v, err := run("uname", "-m"); err == nil {
		info.Machine = strings.TrimSpace(v)
	}
	info.Hostname, _ = os.Hostname()
	// kern.boottime reads like "{ sec = 1734380000, usec = 0 } Mon ..."
	if v, err := run("sysctl", "-n", "kern.boottime"); err == nil {
		if m := regexp.MustCompile(`sec = (\d+)`).FindStringSubmatch(v); m != nil {
			sec, _ := strconv.ParseInt(m[1], 10, 64)
			info.Uptime = time.Since(time.Unix(sec, 0)).Truncate(time.Second)
		}
	}
	return info, nil
}

func parseOSRelease(b []byte) map[string]string {
	vars := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok || strings.HasPrefix(k, "#") {
			continue
		}
		if uq, err := strconv.Unquote(v); err == nil {
			v = uq
		}
		vars[k] = v
	}
	return vars
}
