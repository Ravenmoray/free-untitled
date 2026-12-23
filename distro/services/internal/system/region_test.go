package system

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const testZoneTab = `# tzdb timezone descriptions
#country-code	coordinates	TZ	comments
GB	+513030-0000731	Europe/London
NO	+5955+01045	Europe/Oslo
US	+404251-0740023	America/New_York	Eastern (most areas)
GG	+492717-0023210	Europe/London
`

const testISO3166 = `# ISO 3166 country codes
GB	GBR	826	United Kingdom of Great Britain and Northern Ireland
GG	GGY	831	Guernsey
NO	NOR	578	Norway
US	USA	840	United States of America
`

func newRegionHost(t *testing.T) (*Host, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links and a POSIX shell")
	}
	dir := t.TempDir()
	h := &Host{RCConf: filepath.Join(dir, "etc/rc.conf"), Region: regionPaths{
		Localtime:     filepath.Join(dir, "etc/localtime"),
		ZoneinfoDB:    filepath.Join(dir, "var/db/zoneinfo"),
		Zoneinfo:      filepath.Join(dir, "usr/share/zoneinfo"),
		ISO3166:       filepath.Join(dir, "usr/share/misc/iso3166"),
		XKeyboardConf: filepath.Join(dir, "usr/local/etc/X11/xorg.conf.d/00-keyboard.conf"),
		SetupDoneFile: filepath.Join(dir, "var/db/utd/setup-done"),
	}}
	write := func(path, s string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(h.Region.Zoneinfo, "zone.tab"), testZoneTab)
	write(h.Region.ISO3166, testISO3166)
	for _, z := range []string{"Europe/London", "Europe/Oslo", "America/New_York", "UTC"} {
		write(filepath.Join(h.Region.Zoneinfo, z), "TZif2 test data")
	}
	write(filepath.Join(h.Region.Zoneinfo, "Europe/NotAZone"), "not a zone file")
	write(h.RCConf, "hostname=\"untitled\"\n")
	os.MkdirAll(filepath.Join(dir, "var/db"), 0o755)

	// A stand-in for sysrc(8): -f FILE, then NAME=VALUE to set, -x NAME
	// to unset, or -n -q NAME to get.
	sysrc := `#!/bin/sh
file= unset=
while [ $# -gt 0 ]; do
	case $1 in
	-f) file=$2; shift 2 ;;
	-x) unset=1; shift ;;
	-n|-q) shift ;;
	--) shift; break ;;
	*) break ;;
	esac
done
case $1 in
*=*)	grep -v "^${1%%=*}=" "$file" > "$file.new"
	echo "${1%%=*}=\"${1#*=}\"" >> "$file.new"; mv "$file.new" "$file" ;;
*)	if [ -n "$unset" ]; then
		grep -v "^$1=" "$file" > "$file.new"; mv "$file.new" "$file"
	else
		v=$(sed -n "s/^$1=\"\(.*\)\"\$/\1/p" "$file"); [ -n "$v" ] || exit 1; echo "$v"
	fi ;;
esac
`
	write(filepath.Join(dir, "bin/sysrc"), sysrc)
	os.Chmod(filepath.Join(dir, "bin/sysrc"), 0o755)
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	return h, dir
}

func TestHostTimeZone(t *testing.T) {
	h, _ := newRegionHost(t)
	if zone, err := h.TimeZone(); err != nil || zone != "" {
		t.Fatalf("with no /etc/localtime: %q, %v; want UTC (\"\")", zone, err)
	}
	if err := h.SetTimeZone("Europe/Oslo"); err != nil {
		t.Fatal(err)
	}
	if zone, err := h.TimeZone(); err != nil || zone != "Europe/Oslo" {
		t.Fatalf("got %q, %v; want Europe/Oslo", zone, err)
	}
	// Like tzsetup: a link to the zone's file, and its name recorded.
	if target, _ := os.Readlink(h.Region.Localtime); target != filepath.Join(h.Region.Zoneinfo, "Europe/Oslo") {
		t.Fatalf("/etc/localtime links to %q", target)
	}
	if b, _ := os.ReadFile(h.Region.ZoneinfoDB); string(b) != "Europe/Oslo\n" {
		t.Fatalf("/var/db/zoneinfo has %q", b)
	}
	for _, bad := range []string{"Europe/NotAZone", "Europe/Paris", "../../etc/passwd", "/etc/passwd"} {
		if err := h.SetTimeZone(bad); err == nil {
			t.Errorf("set the time zone to %q", bad)
		}
	}
	if err := h.SetTimeZone(""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(h.Region.Localtime); !os.IsNotExist(err) {
		t.Fatal("UTC kept /etc/localtime")
	}
}

func TestHostTimeZones(t *testing.T) {
	h, _ := newRegionHost(t)
	zones, err := h.TimeZones()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, z := range zones {
		got = append(got, z.Name+"="+strings.Join(z.Countries, "+"))
	}
	want := "UTC= America/New_York=United States of America " +
		"Europe/London=United Kingdom of Great Britain and Northern Ireland+Guernsey Europe/Oslo=Norway"
	if strings.Join(got, " ") != want {
		t.Fatalf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestHostKeyboard(t *testing.T) {
	h, _ := newRegionHost(t)
	if id, err := h.Keyboard(); err != nil || id != "us" {
		t.Fatalf("default: %q, %v; want us", id, err)
	}
	// sysrc gives the default from /etc/defaults/rc.conf for an unset
	// keymap: NO.
	os.WriteFile(h.RCConf, []byte("keymap=\"NO\"\n"), 0o644)
	if id, err := h.Keyboard(); err != nil || id != "us" {
		t.Fatalf("keymap NO: %q, %v; want us", id, err)
	}
	if err := h.SetKeyboard("ch-fr"); err != nil {
		t.Fatal(err)
	}
	if id, err := h.Keyboard(); err != nil || id != "ch-fr" {
		t.Fatalf("got %q, %v; want ch-fr", id, err)
	}
	rc, _ := os.ReadFile(h.RCConf)
	if !strings.Contains(string(rc), `keymap="ch-fr.kbd"`) {
		t.Fatalf("rc.conf:\n%s", rc)
	}
	conf, _ := os.ReadFile(h.Region.XKeyboardConf)
	for _, want := range []string{`Option "XkbLayout" "ch"`, `Option "XkbVariant" "fr"`, `MatchIsKeyboard "on"`} {
		if !strings.Contains(string(conf), want) {
			t.Fatalf("the X configuration lacks %s:\n%s", want, conf)
		}
	}

	// Without the desktop's file, the console's keymap tells.
	os.Remove(h.Region.XKeyboardConf)
	if id, err := h.Keyboard(); err != nil || id != "ch-fr" {
		t.Fatalf("from rc.conf: %q, %v; want ch-fr", id, err)
	}

	// US English is the default: both settings go.
	if err := h.SetKeyboard("us"); err != nil {
		t.Fatal(err)
	}
	rc, _ = os.ReadFile(h.RCConf)
	if strings.Contains(string(rc), "keymap") {
		t.Fatalf("rc.conf still sets a keymap:\n%s", rc)
	}
	if err := h.SetKeyboard("klingon"); err == nil {
		t.Fatal("set an unknown layout")
	}
}

func TestHostSetupDone(t *testing.T) {
	h, _ := newRegionHost(t)
	for _, done := range []bool{false, true, false} {
		if done {
			if err := h.SetSetupDone(true); err != nil {
				t.Fatal(err)
			}
		} else if err := h.SetSetupDone(false); err != nil {
			t.Fatal(err)
		}
		if got, err := h.SetupDone(); err != nil || got != done {
			t.Fatalf("SetupDone = %v, %v; want %v", got, err, done)
		}
	}
}

func TestKeyboardLayouts(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range KeyboardLayouts {
		if seen[k.ID] {
			t.Errorf("%s is listed twice", k.ID)
		}
		seen[k.ID] = true
		id := k.XKBLayout
		if k.XKBVariant != "" {
			id += "-" + k.XKBVariant
		}
		if k.ID != id && k.ID != "latam" {
			t.Errorf("%s: the ID should be the XKB layout and variant, %s", k.ID, id)
		}
		if got, ok := keyboardFromConf(keyboardConf(k)); !ok || got != k.ID {
			t.Errorf("%s: the X configuration reads back as %q", k.ID, got)
		}
		// The console's keymap must exist in the source tree.
		if _, err := os.Stat(filepath.Join("../../../../share/vt/keymaps", k.Keymap)); err != nil {
			t.Errorf("%s: no keymap %s", k.ID, k.Keymap)
		}
	}
}
