package system

import (
	"bufio"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Region is the part of System for the time zone, the keyboard layout,
// and whether the setup assistant has finished.
type Region interface {
	// TimeZone returns the time zone, such as Europe/London, or "" when
	// none is set, which means UTC.
	TimeZone() (string, error)
	// SetTimeZone changes the time zone; "" removes it, leaving UTC.
	SetTimeZone(zone string) error
	// TimeZones lists the time zones to choose from, each with the
	// countries that use it.
	TimeZones() ([]TimeZone, error)

	// Keyboard returns the ID of the keyboard layout set for the
	// console and the desktop, from KeyboardLayouts; "us" when none is.
	Keyboard() (string, error)
	// SetKeyboard sets the layout for the console, now and at startup,
	// and for the desktop from its next start.
	SetKeyboard(id string) error

	// SetupDone reports whether the setup assistant has finished.
	SetupDone() (bool, error)
	SetSetupDone(done bool) error
}

// TimeZone is a time zone and the countries that use it.
type TimeZone struct {
	Name      string   `json:"name"`
	Countries []string `json:"countries,omitempty"`
}

// KeyboardLayout is a keyboard layout as people know it, and its names
// for the console (vt(4) keymaps) and for the desktop (XKB).
type KeyboardLayout struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Keymap     string `json:"keymap"`
	XKBLayout  string `json:"xkb_layout"`
	XKBVariant string `json:"xkb_variant,omitempty"`
}

// KeyboardLayouts are the layouts on offer, most used first.  An ID is
// the XKB layout, with the variant after a hyphen when there is one.
var KeyboardLayouts = []KeyboardLayout{
	{ID: "us", Name: "English (US)", Keymap: "us.kbd", XKBLayout: "us"},
	{ID: "gb", Name: "English (UK)", Keymap: "uk.kbd", XKBLayout: "gb"},
	{ID: "us-intl", Name: "English (US, international)", Keymap: "us.intl.acc.kbd", XKBLayout: "us", XKBVariant: "intl"},
	{ID: "us-dvorak", Name: "English (Dvorak)", Keymap: "us.dvorak.kbd", XKBLayout: "us", XKBVariant: "dvorak"},
	{ID: "de", Name: "German", Keymap: "de.kbd", XKBLayout: "de"},
	{ID: "fr", Name: "French", Keymap: "fr.kbd", XKBLayout: "fr"},
	{ID: "es", Name: "Spanish", Keymap: "es.kbd", XKBLayout: "es"},
	{ID: "latam", Name: "Spanish (Latin American)", Keymap: "latinamerican.kbd", XKBLayout: "latam"},
	{ID: "it", Name: "Italian", Keymap: "it.kbd", XKBLayout: "it"},
	{ID: "pt", Name: "Portuguese", Keymap: "pt.kbd", XKBLayout: "pt"},
	{ID: "br", Name: "Portuguese (Brazil)", Keymap: "br.kbd", XKBLayout: "br"},
	{ID: "nl", Name: "Dutch", Keymap: "nl.kbd", XKBLayout: "nl"},
	{ID: "be", Name: "Belgian", Keymap: "be.kbd", XKBLayout: "be"},
	{ID: "ch", Name: "Swiss German", Keymap: "ch.kbd", XKBLayout: "ch"},
	{ID: "ch-fr", Name: "Swiss French", Keymap: "ch-fr.kbd", XKBLayout: "ch", XKBVariant: "fr"},
	{ID: "ca", Name: "Canadian French", Keymap: "ca-fr.kbd", XKBLayout: "ca"},
	{ID: "se", Name: "Swedish", Keymap: "se.kbd", XKBLayout: "se"},
	{ID: "no", Name: "Norwegian", Keymap: "no.kbd", XKBLayout: "no"},
	{ID: "dk", Name: "Danish", Keymap: "dk.kbd", XKBLayout: "dk"},
	{ID: "fi", Name: "Finnish", Keymap: "fi.kbd", XKBLayout: "fi"},
	{ID: "is", Name: "Icelandic", Keymap: "is.kbd", XKBLayout: "is"},
	{ID: "pl", Name: "Polish", Keymap: "pl.kbd", XKBLayout: "pl"},
	{ID: "cz", Name: "Czech", Keymap: "cz.kbd", XKBLayout: "cz"},
	{ID: "sk", Name: "Slovak", Keymap: "sk.kbd", XKBLayout: "sk"},
	{ID: "hu", Name: "Hungarian", Keymap: "hu.102.kbd", XKBLayout: "hu"},
	{ID: "si", Name: "Slovenian", Keymap: "si.kbd", XKBLayout: "si"},
	{ID: "hr", Name: "Croatian", Keymap: "hr.kbd", XKBLayout: "hr"},
	{ID: "ee", Name: "Estonian", Keymap: "ee.kbd", XKBLayout: "ee"},
	{ID: "lt", Name: "Lithuanian", Keymap: "lt.kbd", XKBLayout: "lt"},
	{ID: "tr", Name: "Turkish", Keymap: "tr.kbd", XKBLayout: "tr"},
	{ID: "gr", Name: "Greek", Keymap: "gr.kbd", XKBLayout: "gr"},
	{ID: "ru", Name: "Russian", Keymap: "ru.kbd", XKBLayout: "ru"},
	{ID: "ua", Name: "Ukrainian", Keymap: "ua.kbd", XKBLayout: "ua"},
	{ID: "il", Name: "Hebrew", Keymap: "il.kbd", XKBLayout: "il"},
	{ID: "jp", Name: "Japanese", Keymap: "jp.kbd", XKBLayout: "jp"},
}

// FindKeyboard returns the layout with the given ID.
func FindKeyboard(id string) (KeyboardLayout, bool) {
	for _, k := range KeyboardLayouts {
		if k.ID == id {
			return k, true
		}
	}
	return KeyboardLayout{}, false
}

// readTimeZones reads zone.tab, which lists a time zone for each place
// that has kept its own clock since 1970, with the country codes that
// use it, and iso3166, which names the countries.  zone.tab keeps a
// zone for each country, so searching for Oslo finds Europe/Oslo.
func readTimeZones(zoneTab, iso3166 io.Reader) ([]TimeZone, error) {
	names := map[string]string{}
	sc := bufio.NewScanner(iso3166)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) >= 4 {
			names[f[0]] = f[3]
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}

	byZone := map[string][]string{}
	sc = bufio.NewScanner(zoneTab)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			return nil, fmt.Errorf("zone.tab: can't read %q", line)
		}
		for _, code := range strings.Split(f[0], ",") {
			country := names[code]
			if country == "" {
				country = code
			}
			if !contains(byZone[f[2]], country) {
				byZone[f[2]] = append(byZone[f[2]], country)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	zones := []TimeZone{{Name: "UTC"}}
	for name, countries := range byZone {
		zones = append(zones, TimeZone{Name: name, Countries: countries})
	}
	sort.Slice(zones[1:], func(i, j int) bool { return zones[i+1].Name < zones[j+1].Name })
	return zones, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// keyboardConf is the X server's configuration for a keyboard layout.
func keyboardConf(k KeyboardLayout) string {
	var b strings.Builder
	b.WriteString("# The desktop's keyboard layout, set by the system services\n")
	b.WriteString("# (the command 'system set-keyboard').\n")
	b.WriteString("Section \"InputClass\"\n")
	b.WriteString("\tIdentifier \"Keyboard layout\"\n")
	b.WriteString("\tMatchIsKeyboard \"on\"\n")
	fmt.Fprintf(&b, "\tOption \"XkbLayout\" %q\n", k.XKBLayout)
	if k.XKBVariant != "" {
		fmt.Fprintf(&b, "\tOption \"XkbVariant\" %q\n", k.XKBVariant)
	}
	b.WriteString("EndSection\n")
	return b.String()
}

// keyboardFromConf finds the layout an X configuration file sets.
func keyboardFromConf(conf string) (string, bool) {
	var layout, variant string
	for _, line := range strings.Split(conf, "\n") {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "Option" {
			v := strings.Trim(f[2], `"`)
			switch strings.Trim(f[1], `"`) {
			case "XkbLayout":
				layout = v
			case "XkbVariant":
				variant = v
			}
		}
	}
	for _, k := range KeyboardLayouts {
		if k.XKBLayout == layout && k.XKBVariant == variant {
			return k.ID, true
		}
	}
	return "", false
}
