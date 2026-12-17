package system

import (
	"reflect"
	"testing"
	"time"
)

func TestParseBectlList(t *testing.T) {
	out := "default\tN\t/\t1.21G\t2026-12-17 00:11\n" +
		"update-2026-12-17\tR\t-\t8.5M\t2026-12-17 09:30\n"
	got := parseBectlList(out, time.UTC)
	want := []BootEnv{
		{Name: "default", Running: true, Space: "1.21G", Created: time.Date(2026, 12, 17, 0, 11, 0, 0, time.UTC)},
		{Name: "update-2026-12-17", Next: true, Space: "8.5M", Created: time.Date(2026, 12, 17, 9, 30, 0, 0, time.UTC)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if got := parseBectlList("default\tNR\t/\t-\t2026-12-17 00:11\n", time.UTC); !got[0].Running || !got[0].Next || got[0].Space != "" {
		t.Fatalf("NR: %+v", got)
	}
}

func TestParsePkgVersion(t *testing.T) {
	out := `curl-8.10.1                        <   needs updating (remote has 8.11.0)
git-2.47.0                         <   needs updating (remote has 2.47.1)
pkg-2.4.2                          =   up-to-date with remote
py311-pip-24.2_1                   <   needs updating (remote has 24.3.1)
FreeBSD-runtime-15.2p1             <   needs updating (remote has 15.2p2)
gnome-desktop-44.1,1               >   succeeds remote (remote has 44.0)
oldthing-1.0                       ?   orphaned: misc/oldthing
`
	want := []PackageUpdate{
		{Name: "curl", Installed: "8.10.1", Available: "8.11.0"},
		{Name: "git", Installed: "2.47.0", Available: "2.47.1"},
		{Name: "py311-pip", Installed: "24.2_1", Available: "24.3.1"},
		{Name: "FreeBSD-runtime", Installed: "15.2p1", Available: "15.2p2"},
	}
	if got := parsePkgVersion(out); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
