package system

import (
	"fmt"
	"slices"
	"strings"
)

// fakeNet is the network part of Fake: a laptop with wired Ethernet
// (em0, on DHCP) and Wi-Fi (wlan0 on iwlwifi0), connected to "Home".
// Known networks are kept as wpa_supplicant.conf text, using the same
// code as the real system.
type fakeNet struct {
	ifaces     []*Interface
	gateway    string
	gatewayIf  string
	resolvconf map[string]string
	wpa        string
	kept       map[string]string
	inRange    []AccessPoint
	key        []byte
}

// The fake's Wi-Fi passwords.
const (
	FakeHomePassword = "home-wifi-password"
)

func newFakeNet() fakeNet {
	return fakeNet{
		ifaces: []*Interface{
			{Name: "em0", Kind: "ethernet", Up: true, Link: true, MAC: "52:54:00:12:34:56",
				IPv4: []string{"10.0.2.15/24"}, Media: "Ethernet autoselect (1000baseT <full-duplex>)"},
			{Name: "lo0", Kind: "loopback", Up: true, IPv4: []string{"127.0.0.1/8"}},
			{Name: "wlan0", Kind: "wifi", Up: true, Link: true, MAC: "8c:16:45:aa:bb:cc",
				IPv4: []string{"192.168.1.23/24"}, Media: "IEEE 802.11 Wireless Ethernet autoselect mode 11ac"},
		},
		gateway:    "10.0.2.2",
		gatewayIf:  "em0",
		resolvconf: map[string]string{},
		wpa: wpaHeader + `network={
	ssid="Home"
	psk="` + FakeHomePassword + `"
	priority=5
}

network={
	ssid="Cafe"
	key_mgmt=NONE
	priority=0
}
`,
		kept: map[string]string{},
		inRange: []AccessPoint{
			{SSID: "Home", BSSID: "aa:aa:aa:00:00:01", Frequency: 5180, Signal: -45, Security: "wpa"},
			{SSID: "Office", BSSID: "aa:aa:aa:00:00:04", Frequency: 5500, Signal: -60, Security: "other"},
			{SSID: "Cafe", BSSID: "aa:aa:aa:00:00:02", Frequency: 2437, Signal: -70, Security: "open"},
			{SSID: "Neighbour", BSSID: "aa:aa:aa:00:00:03", Frequency: 2462, Signal: -82, Security: "wpa"},
		},
		key: []byte("fake wifi key"),
	}
}

// fakeRC is the network part of the fake's rc.conf.
var fakeRC = map[string]string{
	"ifconfig_em0":   "DHCP",
	"wlans_iwlwifi0": "wlan0",
	"ifconfig_wlan0": "WPA DHCP",
}

func (n *fakeNet) iface(name string) *Interface {
	for _, i := range n.ifaces {
		if i.Name == name {
			return i
		}
	}
	return nil
}

func (f *Fake) Interfaces() ([]Interface, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Interface
	for _, i := range f.net.ifaces {
		c := *i
		c.IPv4, c.IPv6 = slices.Clone(i.IPv4), slices.Clone(i.IPv6)
		out = append(out, c)
	}
	return out, nil
}

func (f *Fake) DefaultRoute() (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.net.gateway, f.net.gatewayIf, nil
}

func (f *Fake) SetDefaultRoute(gateway string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("route", gateway); err != nil {
		return err
	}
	f.net.gateway, f.net.gatewayIf = gateway, ""
	if gateway == "" {
		return nil
	}
	for _, i := range f.net.ifaces {
		for _, a := range i.IPv4 {
			if p, err := ParsePrefix(a, ""); err == nil {
				if g, err := ParsePrefix(gateway+"/32", ""); err == nil && p.Masked().Contains(g.Addr()) {
					f.net.gatewayIf = i.Name
				}
			}
		}
	}
	if f.net.gatewayIf == "" {
		return fmt.Errorf("route: writing to routing socket: Network is unreachable")
	}
	return nil
}

func (f *Fake) Nameservers() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v, ok := f.net.resolvconf["name_servers"]; ok {
		return strings.Fields(v), nil
	}
	return []string{"10.0.2.3"}, nil
}

// leases are the addresses the fake's DHCP servers give out.
var fakeLeases = map[string][2]string{
	"em0":   {"10.0.2.15/24", "10.0.2.2"},
	"wlan0": {"192.168.1.23/24", "192.168.1.1"},
}

// StartInterface applies the interface's rc.conf settings, as service
// netif start would.
func (f *Fake) StartInterface(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("netif-start", name); err != nil {
		return err
	}
	i := f.net.iface(name)
	if i == nil {
		if name != fakeRC["wlans_iwlwifi0"] {
			return fmt.Errorf("ifconfig: interface %s does not exist", name)
		}
		i = &Interface{Name: name, Kind: "wifi", MAC: "8c:16:45:aa:bb:cc"}
		f.net.ifaces = append(f.net.ifaces, i)
	}
	v, own := f.rc["ifconfig_"+name]
	if !own {
		v = f.rc["ifconfig_DEFAULT"]
	}
	cfg := strings.Fields(v)
	// Like ifconfig, which takes one address family at a time.
	if j := slices.Index(cfg, "inet"); j >= 0 && slices.Contains(cfg[j:], "inet6") {
		return fmt.Errorf("ifconfig: inet6: bad value")
	}
	i.Up, i.Link, i.IPv4 = true, true, nil
	f.net.gateway, f.net.gatewayIf = "", ""
	for j, t := range cfg {
		switch {
		case strings.EqualFold(t, "DHCP") || strings.EqualFold(t, "SYNCDHCP"):
			lease := fakeLeases[name]
			i.IPv4 = []string{lease[0]}
			f.net.gateway, f.net.gatewayIf = lease[1], name
		case t == "inet" && j+1 < len(cfg):
			i.IPv4 = []string{cfg[j+1]}
		}
	}
	return nil
}

func (f *Fake) StopInterface(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("netif-stop", name); err != nil {
		return err
	}
	i := f.net.iface(name)
	if i == nil {
		return nil
	}
	if i.Kind == "wifi" {
		// service netif stop destroys wlan interfaces.
		f.net.ifaces = slices.DeleteFunc(f.net.ifaces, func(x *Interface) bool { return x == i })
	}
	i.Up, i.Link, i.IPv4 = false, false, nil
	if f.net.gatewayIf == name {
		f.net.gateway, f.net.gatewayIf = "", ""
	}
	return nil
}

func (f *Fake) ResolvconfGet(name string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.net.resolvconf[name]
	return v, ok, nil
}

func (f *Fake) ResolvconfSet(name, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("resolvconf", name); err != nil {
		return err
	}
	f.net.resolvconf[name] = value
	return nil
}

func (f *Fake) ResolvconfUnset(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.net.resolvconf, name)
	return nil
}

func (f *Fake) UpdateResolvConf() error { return nil }

func (f *Fake) WirelessDevices() ([]string, error) { return []string{"iwlwifi0"}, nil }

func (f *Fake) WifiStatus(iface string) (WifiStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.net.iface(iface)
	if i == nil || !i.Up || i.Kind != "wifi" {
		return WifiStatus{}, nil
	}
	// Join the preferred known network in range, as wpa_supplicant
	// would.
	c, err := parseWpaConf(f.net.wpa)
	if err != nil {
		return WifiStatus{}, err
	}
	best, bestPrio := AccessPoint{}, -1
	for _, n := range c.networks(f.net.key) {
		for _, ap := range f.net.inRange {
			if ap.SSID == n.SSID && ap.Security == n.Security && n.Priority > bestPrio {
				best, bestPrio = ap, n.Priority
			}
		}
	}
	if bestPrio < 0 {
		return WifiStatus{Running: true, State: "SCANNING"}, nil
	}
	sec := "NONE"
	if best.Security == "wpa" {
		sec = "WPA2-PSK"
	}
	return WifiStatus{Running: true, State: "COMPLETED", SSID: best.SSID, Security: sec, Signal: best.Signal}, nil
}

func (f *Fake) ScanWifi(iface string, fresh bool) ([]AccessPoint, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := f.net.iface(iface); i == nil || !i.Up {
		return nil, fmt.Errorf("wpa_cli: Failed to connect to non-global ctrl_ifname: %s", iface)
	}
	return slices.Clone(f.net.inRange), nil
}

func (f *Fake) WifiNetworks() ([]WifiNetwork, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := parseWpaConf(f.net.wpa)
	if err != nil {
		return nil, err
	}
	return c.networks(f.net.key), nil
}

type fakePasswords map[string]string

func (p fakePasswords) keep(fp, psk string) error { p[fp] = psk; return nil }
func (p fakePasswords) kept(fp string) (string, bool) {
	v, ok := p[fp]
	return v, ok
}

func (f *Fake) SaveWifiNetwork(n WifiNetwork, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("wifi-save", n.SSID); err != nil {
		return err
	}
	c, err := parseWpaConf(f.net.wpa)
	if err != nil {
		return err
	}
	if err := saveWifiNetwork(c, f.net.key, n, password, fakePasswords(f.net.kept)); err != nil {
		return err
	}
	f.net.wpa = c.String()
	return nil
}

func (f *Fake) RemoveWifiNetwork(ssid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, err := parseWpaConf(f.net.wpa)
	if err != nil {
		return err
	}
	if _, err := removeWifiNetwork(c, f.net.key, ssid, fakePasswords(f.net.kept)); err != nil {
		return err
	}
	f.net.wpa = c.String()
	return nil
}

// WifiPassword returns the password saved for a known network, for tests.
func (f *Fake) WifiPassword(ssid string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	c, _ := parseWpaConf(f.net.wpa)
	if b := c.find(ssid); b != nil {
		return b.psk()
	}
	return "", false
}

// WPAConf returns the fake's wpa_supplicant.conf, for tests.
func (f *Fake) WPAConf() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.net.wpa
}
