package system

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Networking goes through the same rc scripts and tools an administrator
// would use: service netif, route, openresolv's resolvconf, and
// wpa_supplicant (configured in its file, controlled with wpa_cli).

func (h *Host) Interfaces() ([]Interface, error) {
	out, err := run("ifconfig", "-a", "-f", "inet:cidr,inet6:cidr")
	if err != nil {
		return nil, err
	}
	return parseIfconfig(out), nil
}

func (h *Host) DefaultRoute() (string, string, error) {
	out, err := run("route", "-n", "get", "-inet", "default")
	if err != nil {
		var ce *CommandError
		if errors.As(err, &ce) && (strings.Contains(ce.Message, "not in table") || strings.Contains(ce.Message, "not been found")) {
			return "", "", nil
		}
		return "", "", err
	}
	gw, iface := parseRouteGet(out)
	return gw, iface, nil
}

func (h *Host) SetDefaultRoute(gateway string) error {
	cur, _, err := h.DefaultRoute()
	if err != nil {
		return err
	}
	switch {
	case cur == gateway:
		return nil
	case gateway == "":
		_, err = run("route", "-n", "delete", "-inet", "default")
	case cur == "":
		_, err = run("route", "-n", "add", "-inet", "default", gateway)
	default:
		_, err = run("route", "-n", "change", "-inet", "default", gateway)
	}
	return err
}

func (h *Host) Nameservers() ([]string, error) {
	b, err := os.ReadFile(h.ResolvConf)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseResolvConf(string(b)), nil
}

func (h *Host) StartInterface(name string) error {
	if _, err := run("service", "netif", "start", name); err != nil {
		return err
	}
	// For a DHCP interface without SYNCDHCP, devd starts dhclient when
	// the link comes up.  If the link was already up, do what devd
	// would; the script does nothing for other interfaces, or when
	// dhclient is already running.
	ifs, _ := h.Interfaces()
	for _, i := range ifs {
		if i.Name == name && i.Link {
			run("service", "dhclient", "quietstart", name)
		}
	}
	return nil
}

func (h *Host) StopInterface(name string) error {
	_, err := run("service", "netif", "stop", name)
	return err
}

func (h *Host) ResolvconfGet(name string) (string, bool, error) {
	if _, err := os.Stat(h.ResolvconfConf); errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return sysrcGet(h.ResolvconfConf, name)
}

func (h *Host) ResolvconfSet(name, value string) error {
	if _, err := os.Stat(h.ResolvconfConf); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(h.ResolvconfConf, nil, 0o644); err != nil {
			return err
		}
	}
	return sysrcSet(h.ResolvconfConf, name, value)
}

func (h *Host) ResolvconfUnset(name string) error {
	if _, err := os.Stat(h.ResolvconfConf); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return sysrcUnset(h.ResolvconfConf, name)
}

func (h *Host) UpdateResolvConf() error {
	_, err := run("resolvconf", "-u")
	return err
}

func (h *Host) WirelessDevices() ([]string, error) {
	out, err := run("sysctl", "-n", "net.wlan.devices")
	if err != nil {
		return nil, err
	}
	return strings.Fields(out), nil
}

func wpaCLI(iface string, args ...string) (string, error) {
	return run("wpa_cli", append([]string{"-i", iface}, args...)...)
}

func (h *Host) WifiStatus(iface string) (WifiStatus, error) {
	out, err := wpaCLI(iface, "status")
	if err != nil {
		// wpa_supplicant isn't running for it, so Wi-Fi is off.
		return WifiStatus{}, nil
	}
	st := parseWpaStatus(out)
	if poll, err := wpaCLI(iface, "signal_poll"); err == nil {
		for _, line := range strings.Split(poll, "\n") {
			if v, ok := strings.CutPrefix(line, "RSSI="); ok {
				fmt.Sscanf(v, "%d", &st.Signal)
			}
		}
	}
	return st, nil
}

func (h *Host) ScanWifi(iface string, fresh bool) ([]AccessPoint, error) {
	if fresh {
		if _, err := wpaCLI(iface, "scan"); err != nil {
			return nil, err
		}
		// Results arrive over the next few seconds.
		time.Sleep(4 * time.Second)
	}
	out, err := wpaCLI(iface, "scan_results")
	if err != nil {
		return nil, err
	}
	return parseScanResults(out), nil
}

// wifiKey is the key Wi-Fi password fingerprints are made with.  It is
// made once per machine and only root can read it.
func (h *Host) wifiKey() ([]byte, error) {
	path := filepath.Join(h.WifiState, "key")
	b, err := os.ReadFile(path)
	if err == nil && len(b) == 32 {
		return b, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	b = make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(h.WifiState, 0o700); err != nil {
		return nil, err
	}
	return b, writeFileSync(path, b, 0o600)
}

func (h *Host) readWpaConf() (*wpaConf, error) {
	b, err := os.ReadFile(h.WPAConf)
	if errors.Is(err, fs.ErrNotExist) {
		return parseWpaConf(wpaHeader)
	}
	if err != nil {
		return nil, err
	}
	return parseWpaConf(string(b))
}

// writeWpaConf replaces the file in one step, so wpa_supplicant never
// reads half of it, then tells wpa_supplicant to read it again.  The
// file is what counts: if wpa_supplicant can't be told, it reads the
// file when it next starts.
func (h *Host) writeWpaConf(c *wpaConf) error {
	tmp := h.WPAConf + ".ut-new"
	if err := writeFileSync(tmp, []byte(c.String()), 0o600); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, h.WPAConf); err != nil {
		os.Remove(tmp)
		return err
	}
	ifs, _ := h.Interfaces()
	for _, i := range ifs {
		if i.Kind == "wifi" && i.Up {
			wpaCLI(i.Name, "reconfigure")
		}
	}
	return nil
}

func (h *Host) WifiNetworks() ([]WifiNetwork, error) {
	key, err := h.wifiKey()
	if err != nil {
		return nil, err
	}
	c, err := h.readWpaConf()
	if err != nil {
		return nil, err
	}
	return c.networks(key), nil
}

// hostPasswords keeps forgotten Wi-Fi passwords in files only root can
// read, named by fingerprint.
type hostPasswords struct{ dir string }

func (p hostPasswords) keep(fingerprint, psk string) error {
	path := filepath.Join(p.dir, strings.TrimPrefix(fingerprint, "fp:"))
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	return writeFileSync(path, []byte(psk), 0o600)
}

func (p hostPasswords) kept(fingerprint string) (string, bool) {
	b, err := os.ReadFile(filepath.Join(p.dir, strings.TrimPrefix(fingerprint, "fp:")))
	return string(b), err == nil
}

func (h *Host) SaveWifiNetwork(n WifiNetwork, password string) error {
	key, err := h.wifiKey()
	if err != nil {
		return err
	}
	c, err := h.readWpaConf()
	if err != nil {
		return err
	}
	if err := saveWifiNetwork(c, key, n, password, hostPasswords{filepath.Join(h.WifiState, "passwords")}); err != nil {
		return err
	}
	return h.writeWpaConf(c)
}

func (h *Host) RemoveWifiNetwork(ssid string) error {
	key, err := h.wifiKey()
	if err != nil {
		return err
	}
	c, err := h.readWpaConf()
	if err != nil {
		return err
	}
	changed, err := removeWifiNetwork(c, key, ssid, hostPasswords{filepath.Join(h.WifiState, "passwords")})
	if err != nil || !changed {
		return err
	}
	return h.writeWpaConf(c)
}
