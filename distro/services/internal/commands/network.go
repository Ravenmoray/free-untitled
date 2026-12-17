package commands

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Effect kinds for networking.
const (
	KindIPv4      = "ipv4"         // an interface's IPv4 settings; value is ipv4Config as JSON
	KindDNS       = "dns"          // manual DNS servers; absent means the network's
	KindWifiNet   = "wifi-network" // a known Wi-Fi network; value is wifiSettings as JSON
	KindWifiPower = "wifi-power"   // whether a Wi-Fi interface is on
)

// ---- IPv4 settings ------------------------------------------------------------

// ipv4Config is how an interface gets its IPv4 address.  It lives in
// rc.conf: ifconfig_IF holds the method and address, and defaultrouter
// the router of a manually set up network.
type ipv4Config struct {
	Method  string `json:"method"`            // dhcp, manual or none
	Address string `json:"address,omitempty"` // such as 192.168.1.10/24
	Router  string `json:"router,omitempty"`
}

func (c ipv4Config) state() effect.State {
	b, _ := json.Marshal(c)
	return effect.Is(string(b))
}

func parseIPv4(s effect.State) ipv4Config {
	var c ipv4Config
	json.Unmarshal([]byte(s.Value), &c)
	return c
}

// splitIfconfig separates the IPv4 part of an ifconfig_IF value from
// the rest (WPA, NOAUTO, media options and so on), which is kept as it
// is.  dhcp is the word that asked for DHCP, such as SYNCDHCP.  inet6
// is an IPv6 part, from the word inet6 to the end, as in
// ifconfig_DEFAULT="DHCP inet6 accept_rtadv".
func splitIfconfig(v string) (cfg ipv4Config, others []string, dhcp string, inet6 []string) {
	cfg.Method = "none"
	t := strings.Fields(v)
	for i := 0; i < len(t); i++ {
		switch w := strings.ToUpper(t[i]); {
		case w == "DHCP" || w == "SYNCDHCP" || w == "NOSYNCDHCP":
			cfg.Method, dhcp = "dhcp", t[i]
		case t[i] == "inet6":
			return cfg, others, dhcp, t[i:]
		case t[i] == "inet" && i+1 < len(t):
			addr, mask, n := t[i+1], "", 2
			for i+n+1 < len(t) && (t[i+n] == "netmask" || t[i+n] == "broadcast") {
				if t[i+n] == "netmask" {
					mask = t[i+n+1]
				}
				n += 2
			}
			p, err := system.ParsePrefix(addr, mask)
			if err != nil {
				others = append(others, t[i])
				continue
			}
			cfg.Method, cfg.Address = "manual", p.String()
			i += n - 1
		default:
			others = append(others, t[i])
		}
	}
	return cfg, others, dhcp, nil
}

// joinIfconfig puts an ifconfig_IF value back together.  The address
// goes first, since ifconfig wants the address family before other
// options.  ifconfig takes one address family at a time, so an IPv6
// part can't follow a manual address; the caller moves it to
// ifconfig_IF_ipv6.  With DHCP, rc takes the DHCP word out and runs the
// rest, so the IPv6 part can stay.
func joinIfconfig(cfg ipv4Config, others []string, dhcp string, inet6 []string) string {
	var t []string
	switch cfg.Method {
	case "dhcp":
		if dhcp == "" {
			dhcp = "DHCP"
		}
		t = append(append(slices.Clone(others), dhcp), inet6...)
	case "manual":
		t = append([]string{"inet", cfg.Address}, others...)
	default:
		t = append(slices.Clone(others), inet6...)
	}
	return strings.Join(t, " ")
}

// ifconfigOf returns the rc.conf settings an interface starts with: its
// own ifconfig_IF, or ifconfig_DEFAULT when it has none, as rc does.
// own says whether it has its own; found, whether it has either.
func ifconfigOf(sys system.System, iface string) (v string, own, found bool, err error) {
	v, own, err = sys.RCGet("ifconfig_" + iface)
	if err != nil || own {
		return v, own, own, err
	}
	v, found, err = sys.RCGet("ifconfig_DEFAULT")
	return v, false, found, err
}

func hasWord(words []string, w string) bool {
	return slices.ContainsFunc(words, func(x string) bool { return strings.EqualFold(x, w) })
}

type ipv4Handler struct{ sys system.System }

func (h ipv4Handler) Read(iface string) (effect.State, error) {
	v, _, found, err := ifconfigOf(h.sys, iface)
	if err != nil || !found {
		return effect.Absent, err
	}
	cfg, _, _, _ := splitIfconfig(v)
	if cfg.Method == "manual" {
		r, set, err := h.sys.RCGet("defaultrouter")
		if err != nil {
			return effect.Absent, err
		}
		if set && !strings.EqualFold(r, "NO") {
			cfg.Router = r
		}
	}
	return cfg.state(), nil
}

// Apply stops the interface with its old settings (so dhclient is
// stopped if it was running), writes the new ones, and starts it again.
// rc only sets up a default route for the whole system, so a manual
// router is added here.  If anything fails, it puts the old settings
// back, so the interface is never left half changed.
func (h ipv4Handler) Apply(iface string, to effect.State) error {
	from, err := h.Read(iface)
	if err != nil {
		return err
	}
	// The interface's own settings, which are put back if anything
	// fails; it may have had none and used ifconfig_DEFAULT.
	oldIf, hadIf, err := h.sys.RCGet("ifconfig_" + iface)
	if err != nil {
		return err
	}
	old6, had6, err := h.sys.RCGet("ifconfig_" + iface + "_ipv6")
	if err != nil {
		return err
	}
	oldRouter, hadRouter, err := h.sys.RCGet("defaultrouter")
	if err != nil {
		return err
	}
	current, _, _, err := ifconfigOf(h.sys, iface)
	if err != nil {
		return err
	}
	_, others, dhcp, inet6 := splitIfconfig(current)
	// Wi-Fi that is turned off stays off.
	start := !hasWord(others, "NOAUTO")

	set := func(name, value string, present bool) error {
		if !present {
			return h.sys.RCUnset(name)
		}
		return h.sys.RCSet(name, value)
	}
	write := func(to effect.State) error {
		cfg := parseIPv4(to)
		if cfg.Method == "manual" && len(inet6) > 0 && !had6 {
			// joinIfconfig leaves the IPv6 part out of a manual
			// address; it goes where bsdinstall puts it.  If the
			// interface already has IPv6 settings there, they are
			// the ones rc uses for IPv6.
			if err := h.sys.RCSet("ifconfig_"+iface+"_ipv6", strings.Join(inet6, " ")); err != nil {
				return err
			}
		}
		v := ""
		if to.Present {
			v = joinIfconfig(cfg, others, dhcp, inet6)
		}
		if err := set("ifconfig_"+iface, v, v != ""); err != nil {
			return err
		}
		old := parseIPv4(from)
		switch {
		case cfg.Method == "manual" && cfg.Router != "":
			return h.sys.RCSet("defaultrouter", cfg.Router)
		case old.Router != "" && old.Router == oldRouter:
			// The router belonged to this interface's old settings.
			return h.sys.RCUnset("defaultrouter")
		}
		return nil
	}
	// The old manual route goes before the interface starts again, so a
	// DHCP lease that brings the same router keeps its route.
	dropOldRoute := func() error {
		if old := parseIPv4(from); old.Router != "" {
			if gw, _, err := h.sys.DefaultRoute(); err == nil && gw == old.Router {
				return h.sys.SetDefaultRoute("")
			}
		}
		return nil
	}

	if err := h.sys.StopInterface(iface); err != nil {
		return err
	}
	err = write(to)
	if err == nil {
		err = dropOldRoute()
	}
	if err == nil && start {
		err = h.sys.StartInterface(iface)
	}
	if cfg := parseIPv4(to); err == nil && start && cfg.Method == "manual" && cfg.Router != "" {
		err = h.sys.SetDefaultRoute(cfg.Router)
	}
	if err == nil {
		return nil
	}
	// Put things back as they were.
	h.sys.StopInterface(iface)
	set("ifconfig_"+iface, oldIf, hadIf)
	set("ifconfig_"+iface+"_ipv6", old6, had6)
	set("defaultrouter", oldRouter, hadRouter)
	if start {
		h.sys.StartInterface(iface)
		if old := parseIPv4(from); old.Method == "manual" && old.Router != "" {
			h.sys.SetDefaultRoute(old.Router)
		}
	}
	return err
}

func (ipv4Handler) Describe(iface string, from, to effect.State) string {
	if !to.Present {
		return "Remove " + iface + "'s network settings"
	}
	cfg := parseIPv4(to)
	switch cfg.Method {
	case "dhcp":
		return "Get an address for " + iface + " automatically (DHCP)"
	case "manual":
		s := fmt.Sprintf("Give %s the address %s", iface, cfg.Address)
		if cfg.Router != "" {
			s += " and the router " + cfg.Router
		}
		return s
	}
	return "Turn off IPv4 on " + iface
}

func (ipv4Handler) CanRestore(from, to effect.State) bool { return true }

// ---- DNS ----------------------------------------------------------------------

// manualDNSKey is the only source of DNS servers resolvconf(8) accepts
// while servers are set by hand.  Nothing provides it, so only the
// servers in name_servers are used.
const manualDNSKey = "ut-manual-dns"

type dnsHandler struct{ sys system.System }

func (h dnsHandler) Read(string) (effect.State, error) {
	v, set, err := h.sys.ResolvconfGet("name_servers")
	if err != nil || !set {
		return effect.Absent, err
	}
	return effect.Is(v), nil
}

func (h dnsHandler) Apply(_ string, to effect.State) error {
	if to.Present {
		if err := h.sys.ResolvconfSet("name_servers", to.Value); err != nil {
			return err
		}
		if err := h.sys.ResolvconfSet("allow_keys", manualDNSKey); err != nil {
			return err
		}
	} else {
		if err := h.sys.ResolvconfUnset("name_servers"); err != nil {
			return err
		}
		if v, _, _ := h.sys.ResolvconfGet("allow_keys"); v == manualDNSKey {
			if err := h.sys.ResolvconfUnset("allow_keys"); err != nil {
				return err
			}
		}
	}
	return h.sys.UpdateResolvConf()
}

func (dnsHandler) Describe(_ string, from, to effect.State) string {
	if !to.Present {
		return "Use the DNS servers the network provides"
	}
	return "Use only the DNS servers " + strings.Join(strings.Fields(to.Value), ", ")
}

func (dnsHandler) CanRestore(from, to effect.State) bool { return true }

// ---- Wi-Fi --------------------------------------------------------------------

// wifiSettings is what a wifi-network effect records about a known
// network.  Key fingerprints the password; newKey stands for a password
// that is about to be set.
type wifiSettings struct {
	Security string `json:"security"`
	Hidden   bool   `json:"hidden,omitempty"`
	Priority int    `json:"priority"`
	Key      string `json:"key,omitempty"`
}

const newKey = "new"

func (w wifiSettings) state() effect.State {
	b, _ := json.Marshal(w)
	return effect.Is(string(b))
}

func parseWifi(s effect.State) wifiSettings {
	var w wifiSettings
	json.Unmarshal([]byte(s.Value), &w)
	return w
}

func settingsOf(n system.WifiNetwork) wifiSettings {
	return wifiSettings{Security: n.Security, Hidden: n.Hidden, Priority: n.Priority, Key: n.Key}
}

type wifiNetHandler struct{ sys system.System }

func findWifi(sys system.System, ssid string) (system.WifiNetwork, bool, error) {
	nets, err := sys.WifiNetworks()
	if err != nil {
		return system.WifiNetwork{}, false, err
	}
	for _, n := range nets {
		if n.SSID == ssid {
			return n, true, nil
		}
	}
	return system.WifiNetwork{}, false, nil
}

func (h wifiNetHandler) Read(ssid string) (effect.State, error) {
	n, ok, err := findWifi(h.sys, ssid)
	if err != nil || !ok {
		return effect.Absent, err
	}
	return settingsOf(n).state(), nil
}

func (h wifiNetHandler) save(ssid string, to effect.State, password string) error {
	w := parseWifi(to)
	return h.sys.SaveWifiNetwork(system.WifiNetwork{
		SSID: ssid, Security: w.Security, Hidden: w.Hidden, Priority: w.Priority, Key: w.Key,
	}, password)
}

func (h wifiNetHandler) Apply(ssid string, to effect.State) error {
	if !to.Present {
		return h.sys.RemoveWifiNetwork(ssid)
	}
	if parseWifi(to).Key == newKey {
		return fmt.Errorf("can't save a new password for %s without the password itself", ssid)
	}
	return h.save(ssid, to, "")
}

func (h wifiNetHandler) ApplySecret(ssid string, to effect.State, password string) error {
	return h.save(ssid, to, password)
}

func (wifiNetHandler) Describe(ssid string, from, to effect.State) string {
	if !to.Present {
		return "Forget the Wi-Fi network " + ssid
	}
	after := parseWifi(to)
	if !from.Present {
		s := "Add the Wi-Fi network " + ssid
		if after.Hidden {
			s += " (hidden)"
		}
		if after.Key != "" {
			s += " with its password"
		}
		return s
	}
	before := parseWifi(from)
	var parts []string
	if after.Key != before.Key {
		parts = append(parts, "save a new password for "+ssid)
	}
	if after.Priority != before.Priority {
		parts = append(parts, "prefer "+ssid+" to other networks")
	}
	if after.Hidden != before.Hidden || after.Security != before.Security {
		parts = append(parts, "change how "+ssid+" is joined")
	}
	if len(parts) == 0 {
		return "Save the Wi-Fi network " + ssid
	}
	s := strings.Join(parts, " and ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// Forgotten networks keep their passwords, so they can come back.
func (wifiNetHandler) CanRestore(from, to effect.State) bool {
	return !to.Present || parseWifi(to).Key != newKey
}

// wifiPowerHandler's state is Present when the Wi-Fi interface is on.
// Turning it off also adds NOAUTO to its rc.conf settings, so it stays
// off after a restart, as people expect.
type wifiPowerHandler struct{ sys system.System }

func (h wifiPowerHandler) Read(iface string) (effect.State, error) {
	ifs, err := h.sys.Interfaces()
	if err != nil {
		return effect.Absent, err
	}
	for _, i := range ifs {
		if i.Name == iface && i.Up {
			return effect.Is(""), nil
		}
	}
	return effect.Absent, nil
}

func (h wifiPowerHandler) Apply(iface string, to effect.State) error {
	v, own, found, err := ifconfigOf(h.sys, iface)
	if err != nil {
		return err
	}
	words := slices.DeleteFunc(strings.Fields(v), func(w string) bool { return strings.EqualFold(w, "NOAUTO") })
	if to.Present {
		if own {
			if err := h.sys.RCSet("ifconfig_"+iface, strings.Join(words, " ")); err != nil {
				return err
			}
		}
		// service netif start brings an interface up even with NOAUTO;
		// removing it above only matters at the next boot.
		return h.sys.StartInterface(iface)
	}
	if err := h.sys.StopInterface(iface); err != nil {
		return err
	}
	if !found {
		return nil
	}
	// With only ifconfig_DEFAULT, the interface gets its own settings,
	// so that it alone stays off.
	return h.sys.RCSet("ifconfig_"+iface, strings.Join(append([]string{"NOAUTO"}, words...), " "))
}

func (wifiPowerHandler) Describe(iface string, from, to effect.State) string {
	if to.Present {
		return "Turn Wi-Fi on (" + iface + ")"
	}
	return "Turn Wi-Fi off (" + iface + ")"
}

func (wifiPowerHandler) CanRestore(from, to effect.State) bool { return true }

// ---- commands -----------------------------------------------------------------

func ifaceArg() registry.Arg {
	return registry.Arg{Name: "name", Kind: registry.String, Required: true, Positional: true,
		Help: "the network interface, such as em0 or wlan0, from 'network list'"}
}

// netIfaces are the interfaces people connect with: wired and Wi-Fi.
// A Wi-Fi interface that is off has no interface until it's turned on,
// so configured ones are included too.
func netIface(sys system.System, name string) (system.Interface, error) {
	ifs, err := sys.Interfaces()
	if err != nil {
		return system.Interface{}, err
	}
	for _, i := range ifs {
		if i.Name == name {
			if i.Kind != "ethernet" && i.Kind != "wifi" {
				return i, core.Usage("", "%s isn't a wired or Wi-Fi network interface.", name)
			}
			return i, nil
		}
	}
	if w, err := findWifiIface(sys); err == nil && w.iface == name && w.configured {
		return system.Interface{Name: name, Kind: "wifi"}, nil
	}
	return system.Interface{}, core.NotFound("There is no network interface %q. Run '%s network list' to see them.", name, core.CLIName)
}

func kindLabel(kind string) string {
	switch kind {
	case "ethernet":
		return "Ethernet"
	case "wifi":
		return "Wi-Fi"
	case "loopback":
		return "Loopback"
	}
	return "Other"
}

func linkStatus(i system.Interface) string {
	switch {
	case !i.Up:
		return "off"
	case i.Link:
		return "connected"
	case i.Kind == "ethernet":
		return "no cable"
	}
	return "not connected"
}

type ifaceInfo struct {
	system.Interface
	Status     string     `json:"status"`
	Configured ipv4Config `json:"configured"`
}

func describeConfig(c ipv4Config) string {
	switch c.Method {
	case "dhcp":
		return "automatic (DHCP)"
	case "manual":
		s := "manual"
		if c.Router != "" {
			s += ", router " + c.Router
		}
		return s
	}
	return "not set up"
}

func ifaceDetails(sys system.System, i system.Interface) (ifaceInfo, error) {
	info := ifaceInfo{Interface: i, Status: linkStatus(i), Configured: ipv4Config{Method: "none"}}
	st, err := ipv4Handler{sys}.Read(i.Name)
	if err != nil {
		return info, err
	}
	if st.Present {
		info.Configured = parseIPv4(st)
	}
	return info, nil
}

// parseDNS reads up to three DNS server addresses, the most the system
// resolver uses, separated by commas or spaces.
func parseDNS(s string) ([]string, error) {
	f := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	if len(f) == 0 || len(f) > 3 {
		return nil, core.Usage("Give one to three addresses, such as 9.9.9.9,149.112.112.112.",
			"%q isn't a list of one to three DNS servers.", s)
	}
	for i, a := range f {
		ip, err := netip.ParseAddr(a)
		if err != nil {
			return nil, core.Usage("", "%q isn't an IP address.", a)
		}
		f[i] = ip.String()
	}
	return f, nil
}

func networkCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "network list",
				Summary: "List wired and Wi-Fi connections and their addresses",
				Args: []registry.Arg{
					{Name: "all", Kind: registry.Bool, Help: "include loopback, bridges, tunnels and so on"},
				},
				Tier: registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				ifs, err := sys.Interfaces()
				if err != nil {
					return nil, err
				}
				list := []ifaceInfo{}
				var lines []string
				for _, i := range ifs {
					if i.Kind != "ethernet" && i.Kind != "wifi" && !a.Bool("all") {
						continue
					}
					info, err := ifaceDetails(sys, i)
					if err != nil {
						return nil, err
					}
					list = append(list, info)
					addr := ""
					if len(i.IPv4) > 0 {
						addr = i.IPv4[0]
					}
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-8s %-9s %-14s %s", i.Name, kindLabel(i.Kind), info.Status, addr), " "))
				}
				if len(list) == 0 {
					return &core.Result{Text: "No wired or Wi-Fi interfaces were found.", Data: list}, nil
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: list}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "network show",
				Summary: "Show a connection's addresses, router and DNS servers",
				Args:    []registry.Arg{ifaceArg()},
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				i, err := netIface(sys, a.String("name"))
				if err != nil {
					return nil, err
				}
				info, err := ifaceDetails(sys, i)
				if err != nil {
					return nil, err
				}
				gw, gwIf, err := sys.DefaultRoute()
				if err != nil {
					return nil, err
				}
				dns, err := sys.Nameservers()
				if err != nil {
					return nil, err
				}
				manualDNS, err := dnsHandler{sys}.Read("servers")
				if err != nil {
					return nil, err
				}
				lines := []string{
					fmt.Sprintf("%s (%s), %s", i.Name, kindLabel(i.Kind), info.Status),
					"Settings:     " + describeConfig(info.Configured),
				}
				if len(i.IPv4) > 0 {
					lines = append(lines, "IPv4:         "+strings.Join(i.IPv4, ", "))
				}
				if len(i.IPv6) > 0 {
					lines = append(lines, "IPv6:         "+strings.Join(i.IPv6, ", "))
				}
				router := ""
				if gwIf == i.Name {
					router = gw
					lines = append(lines, "Router:       "+gw)
				}
				if len(dns) > 0 {
					how := "from the network"
					if manualDNS.Present {
						how = "set by hand"
					}
					lines = append(lines, fmt.Sprintf("DNS servers:  %s (%s)", strings.Join(dns, ", "), how))
				}
				if i.MAC != "" {
					lines = append(lines, "Hardware:     "+i.MAC)
				}
				data := map[string]any{"interface": info, "router": router, "dns": dns, "dns_manual": manualDNS.Present}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: data}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "network use-dhcp",
				Summary: "Get an address automatically from the network (DHCP)",
				Args:    []registry.Arg{ifaceArg()},
				Tier:    registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				i, err := netIface(sys, a.String("name"))
				if err != nil {
					return nil, err
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindIPv4, Target: i.Name, To: ipv4Config{Method: "dhcp"}.state()}},
					Done:      i.Name + " now gets its address automatically",
					Unchanged: i.Name + " already gets its address automatically.",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "network set-address",
				Summary: "Give a connection a fixed IPv4 address",
				Args: []registry.Arg{
					ifaceArg(),
					{Name: "address", Kind: registry.String, Required: true, Positional: true,
						Help: "the address with its prefix length, such as 192.168.1.10/24"},
					{Name: "router", Kind: registry.String,
						Help: "the router to reach other networks through, such as 192.168.1.1"},
				},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				i, err := netIface(sys, a.String("name"))
				if err != nil {
					return nil, err
				}
				p, err := netip.ParsePrefix(a.String("address"))
				if err != nil || !p.Addr().Is4() || p.Bits() < 1 || p.Bits() > 31 {
					return nil, core.Usage("Write it with its prefix length, such as 192.168.1.10/24.",
						"%q isn't an IPv4 address with a prefix length.", a.String("address"))
				}
				if p.Addr() == p.Masked().Addr() {
					return nil, core.Usage("", "%s is the network's own address, not one a computer can use.", p)
				}
				cfg := ipv4Config{Method: "manual", Address: p.String()}
				if r := a.String("router"); r != "" {
					ra, err := netip.ParseAddr(r)
					if err != nil || !ra.Is4() {
						return nil, core.Usage("", "%q isn't an IPv4 address.", r)
					}
					if !p.Masked().Contains(ra) || ra == p.Addr() {
						return nil, core.Usage("The router has to be another address on the same network.",
							"%s isn't on the network %s.", ra, p.Masked())
					}
					cfg.Router = ra.String()
				}
				done := fmt.Sprintf("%s now has the address %s", i.Name, p)
				if cfg.Router != "" {
					done += " and the router " + cfg.Router
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindIPv4, Target: i.Name, To: cfg.state()}},
					Done:      done,
					Unchanged: fmt.Sprintf("%s already has those settings.", i.Name),
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "network set-dns",
				Summary: "Use particular DNS servers instead of the network's",
				Args: []registry.Arg{
					{Name: "servers", Kind: registry.String, Required: true, Positional: true,
						Help: "one to three addresses, separated by commas, such as 9.9.9.9,149.112.112.112"},
				},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				servers, err := parseDNS(a.String("servers"))
				if err != nil {
					return nil, err
				}
				list := strings.Join(servers, ", ")
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindDNS, Target: "servers", To: effect.Is(strings.Join(servers, " "))}},
					Done:      "DNS now uses only " + list,
					Unchanged: "DNS already uses only " + list + ".",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "network use-automatic-dns",
				Summary: "Use the DNS servers the network provides",
				Tier:    registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindDNS, Target: "servers", To: effect.Absent}},
					Done:      "DNS now uses the servers the network provides",
					Unchanged: "DNS already uses the servers the network provides.",
				}, nil
			},
		},
	}
}

// wifiIface is the Wi-Fi interface and the hardware it runs on.
type wifiIface struct {
	iface, device string
	// configured is false when rc.conf has no wlans_DEVICE for it yet.
	configured bool
}

var errNoWifi = core.NotFound("This computer has no Wi-Fi hardware that FreeBSD supports.")

func findWifiIface(sys system.System) (wifiIface, error) {
	devs, err := sys.WirelessDevices()
	if err != nil {
		return wifiIface{}, err
	}
	if len(devs) == 0 {
		return wifiIface{}, errNoWifi
	}
	for _, d := range devs {
		v, set, err := sys.RCGet("wlans_" + d)
		if err != nil {
			return wifiIface{}, err
		}
		if f := strings.Fields(v); set && len(f) > 0 {
			return wifiIface{iface: f[0], device: d, configured: true}, nil
		}
	}
	return wifiIface{iface: "wlan0", device: devs[0]}, nil
}

func signalWord(dbm int) string {
	switch {
	case dbm == 0:
		return ""
	case dbm >= -60:
		return "strong"
	case dbm >= -72:
		return "good"
	}
	return "weak"
}

func securityLabel(s string) string {
	switch s {
	case "wpa":
		return "password"
	case "open":
		return "open"
	}
	return "enterprise/WEP"
}

func wifiCommands(sys system.System) []*core.Command {
	ssidArg := registry.Arg{Name: "network", Kind: registry.String, Required: true, Positional: true,
		Help: "the network's name (SSID)"}
	power := func(on bool) *core.Command {
		verb, summary := "on", "Turn Wi-Fi on"
		if !on {
			verb, summary = "off", "Turn Wi-Fi off; it stays off after a restart"
		}
		return &core.Command{
			Spec: registry.Spec{
				Name: "wifi " + verb, Summary: summary,
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				w, err := findWifiIface(sys)
				if err != nil {
					return nil, err
				}
				var intents []core.Intent
				if on {
					// Set Wi-Fi up the way the installer does, if it
					// never was.
					if !w.configured {
						intents = append(intents, core.Intent{Kind: KindRC, Target: "wlans_" + w.device, To: effect.Is(w.iface)})
					}
					if _, set, err := sys.RCGet("ifconfig_" + w.iface); err != nil {
						return nil, err
					} else if !set {
						intents = append(intents, core.Intent{Kind: KindRC, Target: "ifconfig_" + w.iface, To: effect.Is("WPA DHCP")})
					}
					intents = append(intents, core.Intent{Kind: KindWifiPower, Target: w.iface, To: effect.Is("")})
				} else {
					if !w.configured {
						return &core.Plan{Unchanged: "Wi-Fi is already off."}, nil
					}
					intents = append(intents, core.Intent{Kind: KindWifiPower, Target: w.iface, To: effect.Absent})
				}
				return &core.Plan{
					Intents:   intents,
					Done:      "Turned Wi-Fi " + verb,
					Unchanged: "Wi-Fi is already " + verb + ".",
				}, nil
			},
		}
	}
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "wifi status",
				Summary: "Show whether Wi-Fi is on and which network it's on",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				w, err := findWifiIface(sys)
				if err != nil {
					return nil, err
				}
				on, err := wifiPowerHandler{sys}.Read(w.iface)
				if err != nil {
					return nil, err
				}
				data := map[string]any{"interface": w.iface, "on": on.Present}
				if !on.Present {
					return &core.Result{Text: fmt.Sprintf("Wi-Fi is off. Turn it on with: %s wifi on", core.CLIName), Data: data}, nil
				}
				st, err := sys.WifiStatus(w.iface)
				if err != nil {
					return nil, err
				}
				data["status"] = st
				if !st.Connected() {
					return &core.Result{Text: fmt.Sprintf("Wi-Fi is on, but not connected to a network. See what's in range with: %s wifi scan", core.CLIName), Data: data}, nil
				}
				text := "Wi-Fi is on, connected to " + st.SSID
				if s := signalWord(st.Signal); s != "" {
					text += fmt.Sprintf(" (signal %s, %d dBm)", s, st.Signal)
				}
				text += "."
				ifs, err := sys.Interfaces()
				if err != nil {
					return nil, err
				}
				for _, i := range ifs {
					if i.Name == w.iface && len(i.IPv4) > 0 {
						text += "\nAddress: " + i.IPv4[0]
					}
				}
				return &core.Result{Text: text, Data: data}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "wifi scan",
				Summary: "List the Wi-Fi networks in range",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				w, err := findWifiIface(sys)
				if err != nil {
					return nil, err
				}
				if on, err := (wifiPowerHandler{sys}).Read(w.iface); err != nil {
					return nil, err
				} else if !on.Present {
					return nil, core.Usage(fmt.Sprintf("Turn it on first: %s wifi on", core.CLIName), "Wi-Fi is off.")
				}
				aps, err := sys.ScanWifi(w.iface, true)
				if err != nil {
					return nil, err
				}
				known, err := sys.WifiNetworks()
				if err != nil {
					return nil, err
				}
				st, _ := sys.WifiStatus(w.iface)
				sort.SliceStable(aps, func(i, j int) bool { return aps[i].Signal > aps[j].Signal })
				type row struct {
					system.AccessPoint
					Known     bool `json:"known"`
					Connected bool `json:"connected"`
				}
				rows := []row{}
				var lines []string
				for _, ap := range aps {
					r := row{AccessPoint: ap,
						Known:     slices.ContainsFunc(known, func(n system.WifiNetwork) bool { return n.SSID == ap.SSID }),
						Connected: st.Connected() && st.SSID == ap.SSID}
					rows = append(rows, r)
					note := ""
					if r.Connected {
						note = "connected"
					} else if r.Known {
						note = "known"
					}
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-32s %-7s %-15s %s", ap.SSID, signalWord(ap.Signal), securityLabel(ap.Security), note), " "))
				}
				if len(rows) == 0 {
					return &core.Result{Text: "No Wi-Fi networks are in range.", Data: rows}, nil
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: rows}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "wifi known",
				Summary: "List the Wi-Fi networks this computer joins, most preferred first",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				nets, err := sys.WifiNetworks()
				if err != nil {
					return nil, err
				}
				sort.SliceStable(nets, func(i, j int) bool { return nets[i].Priority > nets[j].Priority })
				type row struct {
					SSID     string `json:"ssid"`
					Security string `json:"security"`
					Hidden   bool   `json:"hidden,omitempty"`
					Priority int    `json:"priority"`
				}
				rows := []row{}
				var lines []string
				for _, n := range nets {
					rows = append(rows, row{n.SSID, n.Security, n.Hidden, n.Priority})
					note := ""
					if n.Hidden {
						note = "hidden"
					}
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-32s %-15s %s", n.SSID, securityLabel(n.Security), note), " "))
				}
				if len(rows) == 0 {
					return &core.Result{Text: fmt.Sprintf("No known networks yet. Join one with: %s wifi join NAME", core.CLIName), Data: rows}, nil
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: rows}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "wifi join",
				Summary: "Join a Wi-Fi network, and prefer it from now on",
				Args: []registry.Arg{
					ssidArg,
					{Name: "password", Kind: registry.Secret, Help: "give the network's password"},
					{Name: "hidden", Kind: registry.Bool, Help: "the network doesn't announce its name"},
				},
				Tier: registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				ssid := a.String("network")
				if ssid == "" || len(ssid) > 32 {
					return nil, core.Usage("", "A Wi-Fi network's name has 1 to 32 characters.")
				}
				w, err := findWifiIface(sys)
				if err != nil {
					return nil, err
				}
				known, err := sys.WifiNetworks()
				if err != nil {
					return nil, err
				}
				var cur *system.WifiNetwork
				top := 0
				for i, n := range known {
					if n.SSID == ssid {
						cur = &known[i]
					} else {
						top = max(top, n.Priority+1)
					}
				}
				if cur != nil && cur.Security == "other" {
					return nil, core.Usage("Change it in /etc/wpa_supplicant.conf.",
						"%s was set up by hand (enterprise or WEP), so it's left alone.", ssid)
				}
				password, hasPW := a["password"]
				set := wifiSettings{Hidden: a.Bool("hidden")}
				switch {
				case hasPW:
					if err := system.CheckWifiPassword(password); err != nil {
						return nil, core.Usage("", "That password can't be used: %v.", err)
					}
					set.Security, set.Key = "wpa", newKey
				case cur != nil:
					set.Security, set.Key, set.Hidden = cur.Security, cur.Key, cur.Hidden || set.Hidden
				default:
					// Find out from the last scan whether it needs a
					// password.
					var aps []system.AccessPoint
					if on, _ := (wifiPowerHandler{sys}).Read(w.iface); on.Present {
						aps, _ = sys.ScanWifi(w.iface, false)
					}
					i := slices.IndexFunc(aps, func(ap system.AccessPoint) bool { return ap.SSID == ssid })
					switch {
					case i >= 0 && aps[i].Security == "wpa":
						return nil, core.Usage(fmt.Sprintf("Run it again with --password: %s wifi join %q --password", core.CLIName, ssid),
							"%s needs a password.", ssid)
					case i >= 0 && aps[i].Security == "other":
						return nil, core.Usage("Set it up in /etc/wpa_supplicant.conf for now.",
							"%s uses enterprise sign-in or WEP, which can't be set up here yet.", ssid)
					case i < 0 && !set.Hidden:
						return nil, core.NotFound("No network called %q is in range. If it's hidden, add --hidden, and --password if it has one.", ssid)
					}
					set.Security = "open"
				}
				set.Priority = top
				if cur != nil && cur.Priority >= top {
					set.Priority = cur.Priority // already preferred
				}
				in := core.Intent{Kind: KindWifiNet, Target: ssid, To: set.state()}
				if hasPW {
					in.Secret = password
				}
				note := fmt.Sprintf("Wi-Fi joins it when it's in range; check with: %s wifi status", core.CLIName)
				if on, _ := (wifiPowerHandler{sys}).Read(w.iface); !on.Present {
					note = fmt.Sprintf("Wi-Fi is off, so it joins it once turned on: %s wifi on", core.CLIName)
				}
				return &core.Plan{
					Intents:   []core.Intent{in},
					Done:      "Joined " + ssid + ", now the preferred network",
					Note:      note,
					Unchanged: ssid + " is already the preferred network.",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "wifi forget",
				Summary: "Stop joining a Wi-Fi network",
				Args:    []registry.Arg{ssidArg},
				Tier:    registry.TierSystem, Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				ssid := a.String("network")
				n, ok, err := findWifi(sys, ssid)
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, core.NotFound("%q isn't a known network. Run '%s wifi known' to see them.", ssid, core.CLIName)
				}
				if n.Security == "other" {
					return nil, core.Usage("Remove it from /etc/wpa_supplicant.conf.",
						"%s was set up by hand (enterprise or WEP), so it's left alone.", ssid)
				}
				return &core.Plan{
					Intents: []core.Intent{{Kind: KindWifiNet, Target: ssid, To: effect.Absent}},
					Done:    "Forgot " + ssid,
				}, nil
			},
		},
		power(true),
		power(false),
	}
}
