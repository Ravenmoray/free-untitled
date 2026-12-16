package system

import (
	"bufio"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// Network is the part of System that manages network interfaces, DNS
// and Wi-Fi.
type Network interface {
	// Interfaces lists network interfaces as they are now.
	Interfaces() ([]Interface, error)
	// DefaultRoute returns the IPv4 default gateway and the interface
	// it is reached through, or "" when there is none.
	DefaultRoute() (gateway, iface string, err error)
	// SetDefaultRoute points the IPv4 default route at a gateway, or
	// removes it when gateway is "".
	SetDefaultRoute(gateway string) error
	// Nameservers lists the DNS servers in use, from /etc/resolv.conf.
	Nameservers() ([]string, error)
	// StartInterface and StopInterface run service netif for one
	// interface, so its settings in rc.conf take effect.
	StartInterface(name string) error
	StopInterface(name string) error

	// ResolvconfGet, ResolvconfSet and ResolvconfUnset edit variables
	// in /etc/resolvconf.conf, and UpdateResolvConf regenerates
	// /etc/resolv.conf from it.
	ResolvconfGet(name string) (string, bool, error)
	ResolvconfSet(name, value string) error
	ResolvconfUnset(name string) error
	UpdateResolvConf() error

	// WirelessDevices lists Wi-Fi hardware, such as iwlwifi0.
	WirelessDevices() ([]string, error)
	// WifiStatus asks wpa_supplicant how a Wi-Fi interface is doing.
	WifiStatus(iface string) (WifiStatus, error)
	// ScanWifi lists the networks in range.  With fresh, the hardware
	// scans again first, which takes a few seconds.
	ScanWifi(iface string, fresh bool) ([]AccessPoint, error)
	// WifiNetworks lists the known networks in wpa_supplicant.conf.
	WifiNetworks() ([]WifiNetwork, error)
	// SaveWifiNetwork adds or changes a known network.  An empty
	// password keeps the one n.Key fingerprints: the network's current
	// password, or one RemoveWifiNetwork or an earlier change set
	// aside.
	SaveWifiNetwork(n WifiNetwork, password string) error
	// RemoveWifiNetwork forgets a network, setting its password aside so
	// SaveWifiNetwork can bring it back.
	RemoveWifiNetwork(ssid string) error
}

// Interface is a network interface as it is now.
type Interface struct {
	Name string `json:"name"`
	// Kind is ethernet, wifi, loopback or other.
	Kind string `json:"kind"`
	// Up is true when the interface is turned on; Link when it has a
	// cable plugged in or is associated with a Wi-Fi network.
	Up    bool     `json:"up"`
	Link  bool     `json:"link"`
	MAC   string   `json:"mac,omitempty"`
	IPv4  []string `json:"ipv4,omitempty"` // as address/prefix
	IPv6  []string `json:"ipv6,omitempty"`
	Media string   `json:"media,omitempty"`
}

// WifiStatus is what wpa_supplicant reports about an interface.
type WifiStatus struct {
	// Running is false when wpa_supplicant isn't running for it.
	Running bool `json:"running"`
	// State is wpa_supplicant's: COMPLETED when connected, otherwise
	// SCANNING, ASSOCIATING, DISCONNECTED and so on.
	State    string `json:"state,omitempty"`
	SSID     string `json:"ssid,omitempty"`
	Security string `json:"security,omitempty"` // such as WPA2-PSK
	Signal   int    `json:"signal_dbm,omitempty"`
}

// Connected reports whether the interface is on a network.
func (s WifiStatus) Connected() bool { return s.Running && s.State == "COMPLETED" }

// AccessPoint is a network found by a scan.
type AccessPoint struct {
	SSID      string `json:"ssid"`
	BSSID     string `json:"bssid"`
	Frequency int    `json:"frequency_mhz"`
	Signal    int    `json:"signal_dbm"`
	// Security is "wpa" for a personal password, "open", or "other"
	// for enterprise and WEP networks.
	Security string `json:"security"`
}

// WifiNetwork is a known network in wpa_supplicant.conf.
type WifiNetwork struct {
	SSID string `json:"ssid"`
	// Security is "wpa", "open", or "other" for networks set up by
	// hand (enterprise, WEP), which are listed but left alone.
	Security string `json:"security"`
	Hidden   bool   `json:"hidden,omitempty"`
	// Priority orders networks in range: higher is preferred.
	Priority int `json:"priority"`
	// Key fingerprints the password: it changes when the password
	// does, but can't be used to find it.
	Key string `json:"key,omitempty"`
}

// WifiFingerprint fingerprints a network's password with a key only
// root can read, so the fingerprint can't be used to guess it.
func WifiFingerprint(key []byte, ssid, password string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(ssid))
	m.Write([]byte{0})
	m.Write([]byte(password))
	return "fp:" + hex.EncodeToString(m.Sum(nil)[:8])
}

// CheckWifiPassword returns why a password can't be used for a WPA
// network, or nil.  WPA takes 8 to 63 printable ASCII characters, or a
// key of exactly 64 hex digits.
func CheckWifiPassword(pw string) error {
	if len(pw) == 64 && isHex(pw) {
		return nil
	}
	if len(pw) < 8 || len(pw) > 63 {
		return errors.New("a Wi-Fi password has 8 to 63 characters")
	}
	for _, c := range pw {
		if c < 0x20 || c > 0x7e {
			return errors.New("a Wi-Fi password can only use letters, digits, spaces and the symbols on a US keyboard")
		}
	}
	return nil
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

// ---- parsing the output of system tools -------------------------------------

// parseIfconfig reads the output of "ifconfig -a -f inet:cidr,inet6:cidr".
func parseIfconfig(out string) []Interface {
	var list []Interface
	var cur *Interface
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			continue
		}
		if line[0] != '\t' && line[0] != ' ' {
			// em0: flags=1008843<UP,BROADCAST,RUNNING,...> metric 0 mtu 1500
			name, rest, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			list = append(list, Interface{Name: name, Kind: "other"})
			cur = &list[len(list)-1]
			if i, j := strings.Index(rest, "<"), strings.Index(rest, ">"); i >= 0 && j > i {
				for _, f := range strings.Split(rest[i+1:j], ",") {
					cur.Up = cur.Up || f == "UP"
					if f == "LOOPBACK" {
						cur.Kind = "loopback"
					}
				}
			}
			continue
		}
		if cur == nil {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "ether":
			cur.MAC = f[1]
		case "inet":
			cur.IPv4 = append(cur.IPv4, f[1])
		case "inet6":
			cur.IPv6 = append(cur.IPv6, f[1])
		case "media:":
			cur.Media = strings.Join(f[1:], " ")
			if f[1] == "Ethernet" && cur.Kind == "other" {
				cur.Kind = "ethernet"
			}
		case "status:":
			cur.Link = f[1] == "active" || f[1] == "associated"
		case "groups:":
			for _, g := range f[1:] {
				if g == "wlan" {
					cur.Kind = "wifi"
				}
			}
		}
	}
	return list
}

// parseRouteGet reads the output of "route -n get -inet default".
func parseRouteGet(out string) (gateway, iface string) {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "gateway":
			gateway = strings.TrimSpace(v)
		case "interface":
			iface = strings.TrimSpace(v)
		}
	}
	return gateway, iface
}

// parseResolvConf lists the nameserver lines of resolv.conf.
func parseResolvConf(b string) []string {
	var out []string
	for _, line := range strings.Split(b, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "nameserver" {
			out = append(out, f[1])
		}
	}
	return out
}

// unescapeWpa decodes text wpa_supplicant prints with printf_encode,
// such as SSIDs: \\ \" \e \n \r \t and \xNN.
func unescapeWpa(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'e':
			b.WriteByte(0x1b)
		case 'x':
			if i+2 < len(s) {
				if v, err := strconv.ParseUint(s[i+1:i+3], 16, 8); err == nil {
					b.WriteByte(byte(v))
					i += 2
					continue
				}
			}
			b.WriteString(`\x`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// parseWpaStatus reads the output of "wpa_cli status".
func parseWpaStatus(out string) WifiStatus {
	st := WifiStatus{Running: true}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), "=")
		if !ok {
			continue
		}
		switch k {
		case "wpa_state":
			st.State = v
		case "ssid":
			st.SSID = unescapeWpa(v)
		case "key_mgmt":
			st.Security = v
		}
	}
	return st
}

// securityOf classifies scan flags such as [WPA2-PSK-CCMP][ESS].
func securityOf(flags string) string {
	switch {
	case strings.Contains(flags, "EAP") || strings.Contains(flags, "WEP"):
		return "other"
	case strings.Contains(flags, "PSK") || strings.Contains(flags, "SAE"):
		return "wpa"
	case strings.Contains(flags, "WPA") || strings.Contains(flags, "RSN"):
		return "other"
	}
	return "open"
}

// parseScanResults reads the output of "wpa_cli scan_results": a header,
// then bssid, frequency, signal, flags and SSID separated by tabs.  The
// strongest signal is kept for each network.
func parseScanResults(out string) []AccessPoint {
	var list []AccessPoint
	seen := map[string]int{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.SplitN(sc.Text(), "\t", 5)
		if len(f) != 5 || strings.Count(f[0], ":") != 5 {
			continue
		}
		ssid := unescapeWpa(f[4])
		if ssid == "" {
			continue // hidden networks don't say who they are
		}
		freq, _ := strconv.Atoi(f[1])
		sig, _ := strconv.Atoi(f[2])
		ap := AccessPoint{SSID: ssid, BSSID: f[0], Frequency: freq, Signal: sig, Security: securityOf(f[3])}
		if i, ok := seen[ssid]; ok {
			if sig > list[i].Signal {
				list[i] = ap
			}
			continue
		}
		seen[ssid] = len(list)
		list = append(list, ap)
	}
	return list
}

// ---- wpa_supplicant.conf ----------------------------------------------------

// wpaHeader starts a new wpa_supplicant.conf, as the installer writes it.
const wpaHeader = `ctrl_interface=/var/run/wpa_supplicant
eapol_version=2
ap_scan=1
fast_reauth=1

`

// wpaConf is wpa_supplicant.conf, kept line for line so that whatever
// isn't changed stays exactly as it was.
type wpaConf struct {
	chunks []wpaChunk
}

type wpaChunk struct {
	text  string    // lines outside network blocks
	block *wpaBlock // or a network={...} block
}

type wpaBlock struct {
	open, close string   // the network={ and } lines
	lines       []string // the lines between them
}

func parseWpaConf(s string) (*wpaConf, error) {
	c := &wpaConf{}
	var text strings.Builder
	var b *wpaBlock
	lines := strings.SplitAfter(s, "\n")
	for _, line := range lines {
		if line == "" {
			continue
		}
		t := strings.TrimSpace(line)
		switch {
		case b == nil && strings.HasPrefix(strings.ReplaceAll(t, " ", ""), "network={"):
			if text.Len() > 0 {
				c.chunks = append(c.chunks, wpaChunk{text: text.String()})
				text.Reset()
			}
			b = &wpaBlock{open: line}
		case b != nil && t == "}":
			b.close = line
			c.chunks = append(c.chunks, wpaChunk{block: b})
			b = nil
		case b != nil:
			b.lines = append(b.lines, line)
		default:
			text.WriteString(line)
		}
	}
	if b != nil {
		return nil, errors.New("wpa_supplicant.conf has a network block with no closing }")
	}
	if text.Len() > 0 {
		c.chunks = append(c.chunks, wpaChunk{text: text.String()})
	}
	return c, nil
}

func (c *wpaConf) String() string {
	var s strings.Builder
	for _, ch := range c.chunks {
		if ch.block == nil {
			s.WriteString(ch.text)
			continue
		}
		s.WriteString(ch.block.open)
		for _, l := range ch.block.lines {
			s.WriteString(l)
		}
		s.WriteString(ch.block.close)
	}
	return s.String()
}

// get returns a setting's raw value; the last one wins, as in
// wpa_supplicant.
func (b *wpaBlock) get(key string) (string, bool) {
	v, ok := "", false
	for _, l := range b.lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "#") {
			continue
		}
		if k, val, found := strings.Cut(t, "="); found && strings.TrimSpace(k) == key {
			v, ok = strings.TrimSpace(val), true
		}
	}
	return v, ok
}

// set replaces a setting, or adds it before the closing brace.
func (b *wpaBlock) set(key, value string) {
	line := "\t" + key + "=" + value + "\n"
	done := false
	var out []string
	for _, l := range b.lines {
		t := strings.TrimSpace(l)
		if k, _, found := strings.Cut(t, "="); found && !strings.HasPrefix(t, "#") && strings.TrimSpace(k) == key {
			if !done {
				out = append(out, line)
				done = true
			}
			continue
		}
		out = append(out, l)
	}
	if !done {
		out = append(out, line)
	}
	b.lines = out
}

func (b *wpaBlock) del(key string) {
	var out []string
	for _, l := range b.lines {
		t := strings.TrimSpace(l)
		if k, _, found := strings.Cut(t, "="); found && !strings.HasPrefix(t, "#") && strings.TrimSpace(k) == key {
			continue
		}
		out = append(out, l)
	}
	b.lines = out
}

// decodeWpaString reads a quoted string, P"..." printf-escaped string or
// hex string, as wpa_supplicant writes SSIDs and passphrases.
func decodeWpaString(v string) (string, bool) {
	switch {
	case strings.HasPrefix(v, `"`):
		end := strings.LastIndex(v, `"`)
		if end <= 0 {
			return "", false
		}
		return v[1:end], true
	case strings.HasPrefix(v, `P"`):
		end := strings.LastIndex(v, `"`)
		if end <= 1 {
			return "", false
		}
		return unescapeWpa(v[2:end]), true
	}
	b, err := hex.DecodeString(v)
	return string(b), err == nil
}

// encodeSSID quotes an SSID when it is plain text, and otherwise writes
// it in hex, which takes any bytes.
func encodeSSID(ssid string) string {
	for i := 0; i < len(ssid); i++ {
		if c := ssid[i]; c < 0x20 || c > 0x7e || c == '"' || c == '\\' {
			return hex.EncodeToString([]byte(ssid))
		}
	}
	return `"` + ssid + `"`
}

// encodePSK writes a passphrase in quotes, or a 64-digit key as it is.
func encodePSK(psk string) string {
	if len(psk) == 64 && isHex(psk) {
		return psk
	}
	return `"` + psk + `"`
}

func (b *wpaBlock) ssid() string {
	v, _ := b.get("ssid")
	s, _ := decodeWpaString(v)
	return s
}

// psk returns the network's passphrase, or its 64-digit key.
func (b *wpaBlock) psk() (string, bool) {
	v, ok := b.get("psk")
	if !ok {
		return "", false
	}
	if len(v) == 64 && isHex(v) {
		return v, true
	}
	return decodeWpaString(v)
}

// security classifies a block the way WifiNetwork.Security says.
func (b *wpaBlock) security() string {
	km, _ := b.get("key_mgmt")
	for _, k := range []string{"wep_key0", "wep_key1", "wep_key2", "wep_key3", "eap", "identity", "sae_password"} {
		if _, ok := b.get(k); ok {
			return "other"
		}
	}
	if _, ok := b.psk(); ok {
		for _, m := range strings.Fields(km) {
			if m != "WPA-PSK" && m != "WPA-PSK-SHA256" && m != "SAE" {
				return "other"
			}
		}
		return "wpa"
	}
	if km == "NONE" {
		return "open"
	}
	return "other"
}

func (b *wpaBlock) network(key []byte) WifiNetwork {
	n := WifiNetwork{SSID: b.ssid(), Security: b.security()}
	if v, _ := b.get("scan_ssid"); v == "1" {
		n.Hidden = true
	}
	if v, ok := b.get("priority"); ok {
		n.Priority, _ = strconv.Atoi(v)
	}
	if psk, ok := b.psk(); ok && n.Security == "wpa" {
		n.Key = WifiFingerprint(key, n.SSID, psk)
	}
	return n
}

// find returns the block for an SSID, or nil.
func (c *wpaConf) find(ssid string) *wpaBlock {
	for _, ch := range c.chunks {
		if ch.block != nil && ch.block.ssid() == ssid {
			return ch.block
		}
	}
	return nil
}

func (c *wpaConf) networks(key []byte) []WifiNetwork {
	var out []WifiNetwork
	for _, ch := range c.chunks {
		if ch.block != nil {
			out = append(out, ch.block.network(key))
		}
	}
	return out
}

// save writes a known network into the file: in place if it's there,
// otherwise at the end.  Settings this doesn't manage, such as bssid,
// are kept.
func (c *wpaConf) save(n WifiNetwork, psk string) error {
	b := c.find(n.SSID)
	if b == nil {
		b = &wpaBlock{open: "network={\n", close: "}\n"}
		if len(c.chunks) > 0 {
			last := c.chunks[len(c.chunks)-1]
			if last.block != nil || !strings.HasSuffix(last.text, "\n\n") {
				c.chunks = append(c.chunks, wpaChunk{text: "\n"})
			}
		}
		c.chunks = append(c.chunks, wpaChunk{block: b})
	} else if b.security() == "other" {
		return fmt.Errorf("%s was set up by hand in wpa_supplicant.conf, so it's left alone", n.SSID)
	}
	b.set("ssid", encodeSSID(n.SSID))
	if n.Hidden {
		b.set("scan_ssid", "1")
	} else {
		b.del("scan_ssid")
	}
	switch n.Security {
	case "wpa":
		if err := CheckWifiPassword(psk); err != nil {
			return err
		}
		if km, _ := b.get("key_mgmt"); km == "NONE" {
			b.del("key_mgmt")
		}
		b.set("psk", encodePSK(psk))
	case "open":
		b.del("psk")
		b.set("key_mgmt", "NONE")
	default:
		return fmt.Errorf("can't save a network with security %q", n.Security)
	}
	b.set("priority", strconv.Itoa(n.Priority))
	return nil
}

func (c *wpaConf) remove(ssid string) bool {
	for i, ch := range c.chunks {
		if ch.block != nil && ch.block.ssid() == ssid {
			c.chunks = append(c.chunks[:i], c.chunks[i+1:]...)
			return true
		}
	}
	return false
}

// passwordKeeper keeps Wi-Fi passwords that were replaced or forgotten,
// by fingerprint, so those changes can be undone.
type passwordKeeper interface {
	keep(fingerprint, psk string) error
	kept(fingerprint string) (string, bool)
}

// saveWifiNetwork is SaveWifiNetwork on a parsed file.
func saveWifiNetwork(c *wpaConf, key []byte, n WifiNetwork, password string, k passwordKeeper) error {
	var old string
	var hadOld bool
	if b := c.find(n.SSID); b != nil {
		old, hadOld = b.psk()
	}
	psk := password
	if n.Security == "wpa" && psk == "" {
		switch {
		case hadOld && WifiFingerprint(key, n.SSID, old) == n.Key:
			psk = old
		case n.Key != "":
			p, ok := k.kept(n.Key)
			if !ok {
				return fmt.Errorf("the password for %s wasn't kept", n.SSID)
			}
			if WifiFingerprint(key, n.SSID, p) != n.Key {
				return fmt.Errorf("the kept password for %s doesn't match", n.SSID)
			}
			psk = p
		default:
			return fmt.Errorf("%s needs a password", n.SSID)
		}
	}
	if hadOld && old != psk {
		if err := k.keep(WifiFingerprint(key, n.SSID, old), old); err != nil {
			return err
		}
	}
	return c.save(n, psk)
}

// removeWifiNetwork is RemoveWifiNetwork on a parsed file.  It reports
// whether the network was there.
func removeWifiNetwork(c *wpaConf, key []byte, ssid string, k passwordKeeper) (bool, error) {
	b := c.find(ssid)
	if b == nil {
		return false, nil
	}
	if b.security() == "other" {
		return false, fmt.Errorf("%s was set up by hand in wpa_supplicant.conf, so it's left alone", ssid)
	}
	if psk, ok := b.psk(); ok {
		if err := k.keep(WifiFingerprint(key, ssid, psk), psk); err != nil {
			return false, err
		}
	}
	return c.remove(ssid), nil
}

// ---- addresses --------------------------------------------------------------

// ParsePrefix reads an address with its prefix length, such as
// 192.168.1.10/24, also accepting an address and netmask written as
// 192.168.1.10 netmask 255.255.255.0 or 0xffffff00.
func ParsePrefix(addr, netmask string) (netip.Prefix, error) {
	if netmask == "" {
		return netip.ParsePrefix(addr)
	}
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return netip.Prefix{}, err
	}
	var m uint32
	if strings.HasPrefix(netmask, "0x") {
		v, err := strconv.ParseUint(netmask[2:], 16, 32)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("bad netmask %q", netmask)
		}
		m = uint32(v)
	} else {
		ma, err := netip.ParseAddr(netmask)
		if err != nil || !ma.Is4() {
			return netip.Prefix{}, fmt.Errorf("bad netmask %q", netmask)
		}
		b := ma.As4()
		m = uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	}
	bits := 0
	for m&0x80000000 != 0 {
		bits++
		m <<= 1
	}
	if m != 0 {
		return netip.Prefix{}, fmt.Errorf("netmask %s has gaps", netmask)
	}
	// PrefixFrom keeps the host's own address; Addr.Prefix would clear
	// it to the network's.
	return netip.PrefixFrom(a, bits), nil
}
