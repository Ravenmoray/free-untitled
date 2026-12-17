package core_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

func iface(t *testing.T, sys *system.Fake, name string) (system.Interface, bool) {
	t.Helper()
	ifs, err := sys.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	for _, i := range ifs {
		if i.Name == name {
			return i, true
		}
	}
	return system.Interface{}, false
}

func gateway(t *testing.T, sys *system.Fake) string {
	t.Helper()
	gw, _, err := sys.DefaultRoute()
	if err != nil {
		t.Fatal(err)
	}
	return gw
}

func TestManualAddressAndUndo(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "network set-address",
		map[string]string{"name": "em0", "address": "10.0.2.50/24", "router": "10.0.2.2"}))

	if got := rc(t, sys, "ifconfig_em0"); got != "inet 10.0.2.50/24" {
		t.Fatalf("ifconfig_em0 = %q", got)
	}
	if got := rc(t, sys, "defaultrouter"); got != "10.0.2.2" {
		t.Fatalf("defaultrouter = %q", got)
	}
	if i, _ := iface(t, sys, "em0"); len(i.IPv4) != 1 || i.IPv4[0] != "10.0.2.50/24" {
		t.Fatalf("em0 addresses %v", i.IPv4)
	}
	if gateway(t, sys) != "10.0.2.2" {
		t.Fatal("the default route should go through the router")
	}

	wantOK(t, undo(e, resp.Change.ID))
	if got := rc(t, sys, "ifconfig_em0"); got != "DHCP" {
		t.Fatalf("after undo ifconfig_em0 = %q", got)
	}
	if got := rc(t, sys, "defaultrouter"); got != "<unset>" {
		t.Fatalf("after undo defaultrouter = %q", got)
	}
	// The DHCP lease brings the same router; its route must survive.
	if i, _ := iface(t, sys, "em0"); len(i.IPv4) != 1 || i.IPv4[0] != "10.0.2.15/24" || gateway(t, sys) != "10.0.2.2" {
		t.Fatalf("after undo em0 %v via %q", i.IPv4, gateway(t, sys))
	}
}

func TestAddressChecks(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	for _, args := range []map[string]string{
		{"name": "em0", "address": "10.0.2.50"},                          // no prefix
		{"name": "em0", "address": "10.0.2.0/24"},                        // the network itself
		{"name": "em0", "address": "10.0.2.50/24", "router": "10.9.9.9"}, // router elsewhere
		{"name": "lo0", "address": "10.0.2.50/24"},                       // not wired or Wi-Fi
	} {
		wantErr(t, call(e, root, "network set-address", args), protocol.ErrUsage)
	}
	wantErr(t, call(e, root, "network use-dhcp", map[string]string{"name": "nope0"}), protocol.ErrNotFound)
	wantOK(t, call(e, root, "network use-dhcp", map[string]string{"name": "em0"}))
}

// Changing the address keeps the rest of an interface's settings, such
// as WPA, and Wi-Fi that is off stays off.
func TestAddressKeepsOtherSettings(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantOK(t, call(e, root, "network set-address", map[string]string{"name": "wlan0", "address": "192.168.1.50/24"}))
	if got := rc(t, sys, "ifconfig_wlan0"); got != "inet 192.168.1.50/24 WPA" {
		t.Fatalf("ifconfig_wlan0 = %q", got)
	}
	wantOK(t, call(e, root, "wifi off", nil))
	wantOK(t, call(e, root, "network use-dhcp", map[string]string{"name": "wlan0"}))
	if got := rc(t, sys, "ifconfig_wlan0"); got != "NOAUTO WPA DHCP" {
		t.Fatalf("ifconfig_wlan0 = %q", got)
	}
	if _, ok := iface(t, sys, "wlan0"); ok {
		t.Fatal("Wi-Fi was off and should have stayed off")
	}
}

func TestFailedAddressChangeIsTakenBack(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	sys.Fail["netif-start em0"] = errors.New("ifconfig: boom")
	wantErr(t, call(e, root, "network set-address",
		map[string]string{"name": "em0", "address": "10.0.2.50/24", "router": "10.0.2.2"}), protocol.ErrFailed)
	if got := rc(t, sys, "ifconfig_em0"); got != "DHCP" {
		t.Fatalf("ifconfig_em0 = %q, want it put back", got)
	}
	if got := rc(t, sys, "defaultrouter"); got != "<unset>" {
		t.Fatalf("defaultrouter = %q, want it put back", got)
	}
}

func TestManualDNS(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "network set-dns", map[string]string{"servers": "9.9.9.9, 2620:fe::fe"}))
	if ns, _ := sys.Nameservers(); strings.Join(ns, " ") != "9.9.9.9 2620:fe::fe" {
		t.Fatalf("nameservers %v", ns)
	}
	if v, _, _ := sys.ResolvconfGet("allow_keys"); v == "" {
		t.Fatal("the network's own DNS servers should be shut out")
	}
	wantOK(t, undo(e, resp.Change.ID))
	if ns, _ := sys.Nameservers(); strings.Join(ns, " ") != "10.0.2.3" {
		t.Fatalf("after undo nameservers %v", ns)
	}
	if _, set, _ := sys.ResolvconfGet("allow_keys"); set {
		t.Fatal("allow_keys should be gone after undo")
	}
	for _, bad := range []string{"", "nope", "1.1.1.1,2.2.2.2,3.3.3.3,4.4.4.4"} {
		wantErr(t, call(e, root, "network set-dns", map[string]string{"servers": bad}), protocol.ErrUsage)
	}
}

func TestWifiJoinForgetAndUndo(t *testing.T) {
	const secret = "Neighbour-Pa55"
	sys := system.NewFake()
	path := filepath.Join(t.TempDir(), "journal.jsonl")
	e := newEngine(t, sys, path, policy)

	joined := wantOK(t, call(e, root, "wifi join", map[string]string{"network": "Neighbour", "password": secret}))
	if pw, _ := sys.WifiPassword("Neighbour"); pw != secret {
		t.Fatalf("saved password %q", pw)
	}
	if st, _ := sys.WifiStatus("wlan0"); st.SSID != "Neighbour" {
		t.Fatalf("should now prefer Neighbour, connected to %q", st.SSID)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), secret) {
		t.Fatal("the journal contains the Wi-Fi password")
	}
	if strings.Contains(joined.Change.Summary, "check with") {
		t.Fatalf("hints don't belong in history: %q", joined.Change.Summary)
	}

	forgot := wantOK(t, call(e, root, "wifi forget", map[string]string{"network": "Home"}))
	if _, ok := sys.WifiPassword("Home"); ok {
		t.Fatal("Home should be forgotten")
	}
	wantOK(t, undo(e, forgot.Change.ID))
	if pw, _ := sys.WifiPassword("Home"); pw != system.FakeHomePassword {
		t.Fatalf("undo should bring Home back with its password, got %q", pw)
	}

	// Undoing the join forgets Neighbour; undoing that brings it back,
	// password and all.
	undone := wantOK(t, undo(e, joined.Change.ID))
	if _, ok := sys.WifiPassword("Neighbour"); ok {
		t.Fatal("undoing the join should forget Neighbour")
	}
	wantOK(t, undo(e, undone.Change.ID))
	if pw, _ := sys.WifiPassword("Neighbour"); pw != secret {
		t.Fatalf("redo should restore the password, got %q", pw)
	}
}

func TestWifiNewPasswordCanBeUndone(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "wifi join", map[string]string{"network": "Home", "password": "a-new-password"}))
	if pw, _ := sys.WifiPassword("Home"); pw != "a-new-password" {
		t.Fatalf("password %q", pw)
	}
	wantOK(t, undo(e, resp.Change.ID))
	if pw, _ := sys.WifiPassword("Home"); pw != system.FakeHomePassword {
		t.Fatalf("undo should restore the old password, got %q", pw)
	}
}

func TestWifiJoinChecks(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantErr(t, call(e, root, "wifi join", map[string]string{"network": "Neighbour"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "wifi join", map[string]string{"network": "Office"}), protocol.ErrUsage)
	wantErr(t, call(e, root, "wifi join", map[string]string{"network": "Nowhere"}), protocol.ErrNotFound)
	wantErr(t, call(e, root, "wifi join", map[string]string{"network": "Neighbour", "password": "short"}), protocol.ErrUsage)

	// Re-joining a known network needs no password.
	wantOK(t, call(e, root, "wifi join", map[string]string{"network": "Cafe"}))
	resp := wantOK(t, call(e, root, "wifi join", map[string]string{"network": "Cafe"}))
	if resp.Change != nil {
		t.Fatal("joining the preferred network again should change nothing")
	}
	// A hidden network is saved even though no scan finds it.
	wantOK(t, call(e, root, "wifi join", map[string]string{"network": "Secret Lab", "hidden": "true"}))
	if !strings.Contains(sys.WPAConf(), "scan_ssid=1") {
		t.Fatalf("hidden network not saved as hidden:\n%s", sys.WPAConf())
	}
	wantErr(t, call(e, root, "wifi forget", map[string]string{"network": "Nowhere"}), protocol.ErrNotFound)
}

func TestWifiOffStaysOff(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "wifi off", nil))
	if got := rc(t, sys, "ifconfig_wlan0"); got != "NOAUTO WPA DHCP" {
		t.Fatalf("ifconfig_wlan0 = %q", got)
	}
	if _, ok := iface(t, sys, "wlan0"); ok {
		t.Fatal("wlan0 should be gone")
	}
	wantErr(t, call(e, root, "wifi scan", nil), protocol.ErrUsage)
	wantOK(t, undo(e, resp.Change.ID))
	if got := rc(t, sys, "ifconfig_wlan0"); got != "WPA DHCP" {
		t.Fatalf("ifconfig_wlan0 = %q", got)
	}
	if st, _ := sys.WifiStatus("wlan0"); !st.Connected() {
		t.Fatal("Wi-Fi should be back on and connected")
	}
}

func TestWifiNeedsAnAdministrator(t *testing.T) {
	sys := system.NewFake()
	e := newEngine(t, sys, "", policy)
	wantErr(t, call(e, ada, "wifi off", nil), protocol.ErrApproval)
	// The agent may make undoable changes on its own.
	wantOK(t, call(e, agent, "wifi join", map[string]string{"network": "Cafe"}))
	wantOK(t, call(e, ada, "wifi status", nil))
}

// FreeBSD's VM images set ifconfig_DEFAULT="DHCP inet6 accept_rtadv"
// and nothing for each interface.  Such an interface reads as DHCP, and
// a manual address moves the IPv6 part to ifconfig_IF_ipv6, since
// ifconfig takes one address family at a time.
func TestDefaultInterfaceSettings(t *testing.T) {
	sys := system.NewFake()
	if err := sys.RCUnset("ifconfig_em0"); err != nil {
		t.Fatal(err)
	}
	if err := sys.RCSet("ifconfig_DEFAULT", "DHCP inet6 accept_rtadv"); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "network show", map[string]string{"name": "em0"}))
	if !strings.Contains(resp.Text, "DHCP") && !strings.Contains(resp.Text, "automatic") {
		t.Fatalf("em0 should read as DHCP:\n%s", resp.Text)
	}
	if resp := wantOK(t, call(e, root, "network use-dhcp", map[string]string{"name": "em0"})); resp.Change != nil {
		t.Fatalf("em0 already uses DHCP, but use-dhcp made change %d", resp.Change.ID)
	}

	resp = wantOK(t, call(e, root, "network set-address",
		map[string]string{"name": "em0", "address": "10.0.2.50/24", "router": "10.0.2.2"}))
	if got := rc(t, sys, "ifconfig_em0"); got != "inet 10.0.2.50/24" {
		t.Fatalf("ifconfig_em0 = %q", got)
	}
	if got := rc(t, sys, "ifconfig_em0_ipv6"); got != "inet6 accept_rtadv" {
		t.Fatalf("ifconfig_em0_ipv6 = %q", got)
	}
	if got := rc(t, sys, "ifconfig_DEFAULT"); got != "DHCP inet6 accept_rtadv" {
		t.Fatalf("ifconfig_DEFAULT changed to %q", got)
	}
	if i, _ := iface(t, sys, "em0"); len(i.IPv4) != 1 || i.IPv4[0] != "10.0.2.50/24" {
		t.Fatalf("em0 addresses %v", i.IPv4)
	}

	wantOK(t, undo(e, resp.Change.ID))
	if i, _ := iface(t, sys, "em0"); len(i.IPv4) != 1 || i.IPv4[0] != "10.0.2.15/24" {
		t.Fatalf("after undo em0 %v", i.IPv4)
	}
	resp = wantOK(t, call(e, root, "network show", map[string]string{"name": "em0"}))
	if strings.Contains(resp.Text, "10.0.2.50") {
		t.Fatalf("after undo em0 still has the manual address:\n%s", resp.Text)
	}
}

// Turning off Wi-Fi that has only ifconfig_DEFAULT gives it settings
// of its own, so it stays off at the next start.
func TestWifiOffWithDefaultSettings(t *testing.T) {
	sys := system.NewFake()
	if err := sys.RCUnset("ifconfig_wlan0"); err != nil {
		t.Fatal(err)
	}
	if err := sys.RCSet("ifconfig_DEFAULT", "WPA DHCP"); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, sys, "", policy)
	resp := wantOK(t, call(e, root, "wifi off", nil))
	if got := rc(t, sys, "ifconfig_wlan0"); got != "NOAUTO WPA DHCP" {
		t.Fatalf("ifconfig_wlan0 = %q", got)
	}
	wantOK(t, undo(e, resp.Change.ID))
	if _, ok := iface(t, sys, "wlan0"); !ok {
		t.Fatal("Wi-Fi should be back on")
	}
	if got := rc(t, sys, "ifconfig_wlan0"); got != "WPA DHCP" {
		t.Fatalf("after undo ifconfig_wlan0 = %q", got)
	}
}
