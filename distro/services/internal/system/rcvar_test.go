package system

import (
	"os"
	"path/filepath"
	"testing"
)

// The base system's own rc scripts, from this source tree.
const baseRCDir = "../../../../libexec/rc/rc.d"

func TestScriptRCVar(t *testing.T) {
	for name, want := range map[string]struct {
		rcvar string
		ok    bool
	}{
		"sshd":     {"sshd_enable", true},
		"ntpd":     {"ntpd_enable", true},
		"zfs":      {"zfs_enable", true},
		"dhclient": {"", true},  // rcvar= on purpose: it needs an interface
		"cleartmp": {"", true},  // rcvar1, so it always runs
		"hostapd":  {"", false}, // set inside a function: ask the script
		"msconvd":  {"", false},
	} {
		got, ok := scriptRCVar(filepath.Join(baseRCDir, name))
		if got != want.rcvar || ok != want.ok {
			t.Errorf("%s: got %q %v, want %q %v", name, got, ok, want.rcvar, want.ok)
		}
	}
	if _, ok := scriptRCVar(filepath.Join(baseRCDir, "no-such-script")); ok {
		t.Error("a missing script must not answer")
	}

	// Every base script either answers with a usable name or none, or
	// leaves it to the script.
	entries, err := os.ReadDir(baseRCDir)
	if err != nil {
		t.Fatal(err)
	}
	answered := 0
	for _, e := range entries {
		got, ok := scriptRCVar(filepath.Join(baseRCDir, e.Name()))
		if !ok {
			continue
		}
		answered++
		if got != "" && !shellName.MatchString(got) {
			t.Errorf("%s: %q is not a variable name", e.Name(), got)
		}
	}
	if answered < len(entries)-5 {
		t.Errorf("only %d of %d scripts answered", answered, len(entries))
	}
}

func TestShellValue(t *testing.T) {
	for in, want := range map[string]string{
		`"sshd_enable"`:        "sshd_enable",
		`'x_enable'`:           "x_enable",
		`${name}_enable`:       "${name}_enable",
		`foo_enable	# comment`: "foo_enable",
		`"a b" # comment`:      "a b",
		``:                     "",
		`"unterminated`:        `"unterminated`,
	} {
		if got := shellValue(in); got != want {
			t.Errorf("shellValue(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNoStatus(t *testing.T) {
	// What "service netif onestatus" prints on FreeBSD 15.2.
	netif := "/etc/rc.d/netif: unknown directive 'status'.\n" +
		"Usage: /etc/rc.d/netif [fast|force|one|quiet](start|stop|restart|rcvar|enable|disable|delete|enabled|describe|extracommands|cloneup|clonedown|clear|restart|vnet)"
	if !noStatus(netif) {
		t.Error("netif has no status")
	}
	if noStatus("ntpd is not running.") {
		t.Error("ntpd has a status; it's just stopped")
	}
}
