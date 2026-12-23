package system

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Where Host keeps the region settings.  They are fields so tests can
// point them at a scratch directory.
type regionPaths struct {
	// Localtime is the link to the time zone's file, and ZoneinfoDB
	// records the zone's name, as tzsetup(8) leaves them.
	Localtime, ZoneinfoDB string
	// Zoneinfo holds the time zone files, zone.tab among them, and
	// ISO3166 names the countries.
	Zoneinfo, ISO3166 string
	// XKeyboardConf sets the desktop's keyboard layout.
	XKeyboardConf string
	// SetupDoneFile exists once the setup assistant has finished.
	SetupDoneFile string
	// Consoles are the virtual terminals a new keymap is loaded into.
	Consoles []string
}

func defaultRegionPaths() regionPaths {
	return regionPaths{
		Localtime:     "/etc/localtime",
		ZoneinfoDB:    "/var/db/zoneinfo",
		Zoneinfo:      "/usr/share/zoneinfo",
		ISO3166:       "/usr/share/misc/iso3166",
		XKeyboardConf: "/usr/local/etc/X11/xorg.conf.d/00-keyboard.conf",
		SetupDoneFile: "/var/db/utd/setup-done",
		Consoles:      []string{"/dev/ttyv0"},
	}
}

func (h *Host) TimeZone() (string, error) {
	if _, err := os.Lstat(h.Region.Localtime); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	// The link names the zone; tzsetup's record is for a copied file.
	if target, err := os.Readlink(h.Region.Localtime); err == nil {
		if zone, ok := strings.CutPrefix(target, h.Region.Zoneinfo+"/"); ok {
			return zone, nil
		}
	}
	b, err := os.ReadFile(h.Region.ZoneinfoDB)
	if err != nil {
		return "", fmt.Errorf("can't tell which time zone %s is: %v", h.Region.Localtime, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// SetTimeZone does what tzsetup(8) does: links /etc/localtime to the
// zone's file and records the zone's name.
func (h *Host) SetTimeZone(zone string) error {
	if zone == "" {
		for _, f := range []string{h.Region.Localtime, h.Region.ZoneinfoDB} {
			if err := os.Remove(f); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	file := filepath.Join(h.Region.Zoneinfo, zone)
	if !validZoneName(zone) || !isTZif(file) {
		return fmt.Errorf("there is no time zone called %q", zone)
	}
	tmp := h.Region.Localtime + ".ut-new"
	os.Remove(tmp)
	if err := os.Symlink(file, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, h.Region.Localtime); err != nil {
		os.Remove(tmp)
		return err
	}
	return writeFileSync(h.Region.ZoneinfoDB, []byte(zone+"\n"), 0o644)
}

func validZoneName(zone string) bool {
	return zone != "" && !strings.HasPrefix(zone, "/") && !strings.Contains(zone, "..")
}

func isTZif(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 4)
	n, _ := f.Read(magic)
	return n == 4 && string(magic) == "TZif"
}

func (h *Host) TimeZones() ([]TimeZone, error) {
	tab, err := os.Open(filepath.Join(h.Region.Zoneinfo, "zone.tab"))
	if err != nil {
		return nil, err
	}
	defer tab.Close()
	iso, err := os.Open(h.Region.ISO3166)
	if err != nil {
		return nil, err
	}
	defer iso.Close()
	return readTimeZones(tab, iso)
}

func (h *Host) Keyboard() (string, error) {
	b, err := os.ReadFile(h.Region.XKeyboardConf)
	if err == nil {
		if id, ok := keyboardFromConf(string(b)); ok {
			return id, nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	// Without the desktop's file, the console's keymap says.  sysrc
	// gives NO, the default in /etc/defaults/rc.conf, when none is set.
	keymap, set, err := h.RCGet("keymap")
	if err != nil || !set || keymap == "" || strings.EqualFold(keymap, "NO") {
		return "us", err
	}
	keymap = strings.TrimSuffix(keymap, ".kbd") + ".kbd"
	for _, k := range KeyboardLayouts {
		if k.Keymap == keymap {
			return k.ID, nil
		}
	}
	return "", fmt.Errorf("the console's keymap, %s, isn't one of the layouts on offer", keymap)
}

// SetKeyboard sets the console's keymap in rc.conf and loads it into
// the console now, and writes the desktop's layout.  US English is the
// default, so it removes both settings.
func (h *Host) SetKeyboard(id string) error {
	k, ok := FindKeyboard(id)
	if !ok {
		return fmt.Errorf("there is no keyboard layout %q", id)
	}
	if id == "us" {
		if err := h.RCUnset("keymap"); err != nil {
			return err
		}
		if err := os.Remove(h.Region.XKeyboardConf); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	} else {
		if err := h.RCSet("keymap", k.Keymap); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(h.Region.XKeyboardConf), 0o755); err != nil {
			return err
		}
		tmp := h.Region.XKeyboardConf + ".ut-new"
		if err := writeFileSync(tmp, []byte(keyboardConf(k)), 0o644); err != nil {
			os.Remove(tmp)
			return err
		}
		if err := os.Rename(tmp, h.Region.XKeyboardConf); err != nil {
			os.Remove(tmp)
			return err
		}
	}
	// The console takes the keymap now.  A computer without one, such as
	// one with only a serial console, takes it at the next start if ever.
	for _, tty := range h.Region.Consoles {
		f, err := os.OpenFile(tty, os.O_RDWR, 0)
		if err != nil {
			continue
		}
		cmd := exec.Command("kbdcontrol", "-l", k.Keymap)
		cmd.Stdin = f
		cmd.Run()
		f.Close()
	}
	return nil
}

func (h *Host) SetupDone() (bool, error) {
	_, err := os.Stat(h.Region.SetupDoneFile)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func (h *Host) SetSetupDone(done bool) error {
	if !done {
		if err := os.Remove(h.Region.SetupDoneFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(h.Region.SetupDoneFile), 0o755); err != nil {
		return err
	}
	return writeFileSync(h.Region.SetupDoneFile,
		[]byte("Set up on "+time.Now().UTC().Format(time.RFC3339)+"\n"), 0o644)
}
