package system

import (
	"reflect"
	"testing"
)

func TestParsePoolDevices(t *testing.T) {
	single := `  pool: zroot
 state: ONLINE
config:

	NAME            STATE     READ WRITE CKSUM
	zroot           ONLINE       0     0     0
	  /dev/vtbd0p4  ONLINE       0     0     0

errors: No known data errors
`
	if got := parsePoolDevices(single); !reflect.DeepEqual(got, []string{"/dev/vtbd0p4"}) {
		t.Errorf("single disk: %q", got)
	}
	mirror := `  pool: zroot
 state: ONLINE
  scan: scrub repaired 0B in 00:00:10 with 0 errors on Thu Dec 17 03:00:00 2026
config:

	NAME                 STATE     READ WRITE CKSUM
	zroot                ONLINE       0     0     0
	  mirror-0           ONLINE       0     0     0
	    /dev/ada0p4.eli  ONLINE       0     0     0
	    /dev/ada1p4.eli  ONLINE       0     0     0

errors: No known data errors
`
	if got := parsePoolDevices(mirror); !reflect.DeepEqual(got, []string{"/dev/ada0p4.eli", "/dev/ada1p4.eli"}) {
		t.Errorf("mirror: %q", got)
	}
}

func TestParseEncryptedDatasets(t *testing.T) {
	out := "zroot\tencryption\toff\n" +
		"zroot\tkeystatus\t-\n" +
		"zroot\tencryptionroot\t-\n" +
		"zroot\tmountpoint\tnone\n" +
		"zroot/home/ada\tencryption\taes-256-gcm\n" +
		"zroot/home/ada\tkeystatus\tavailable\n" +
		"zroot/home/ada\tencryptionroot\tzroot/home/ada\n" +
		"zroot/home/ada\tmountpoint\t/home/ada\n" +
		"zroot/home/bob\tencryption\taes-256-gcm\n" +
		"zroot/home/bob\tkeystatus\tunavailable\n" +
		"zroot/home/bob\tencryptionroot\tzroot/home/bob\n" +
		"zroot/home/bob\tmountpoint\t/home/bob\n"
	want := []EncryptedDataset{
		{Name: "zroot/home/ada", Mountpoint: "/home/ada", Root: "zroot/home/ada", Unlocked: true},
		{Name: "zroot/home/bob", Mountpoint: "/home/bob", Root: "zroot/home/bob", Unlocked: false},
	}
	if got := parseEncryptedDatasets(out); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestParseSwap(t *testing.T) {
	out := "Device:       1024-blocks     Used:\n/dev/ada0p3.eli   2097152         0\n"
	if got := parseSwap(out); !reflect.DeepEqual(got, []string{"/dev/ada0p3.eli"}) {
		t.Errorf("got %q", got)
	}
	if got := parseSwap("Device:       1024-blocks     Used:\n"); got == nil || len(got) != 0 {
		t.Errorf("no swap: want an empty list, got %#v", got)
	}
	if got := parseEncryptedDatasets("zroot\tencryption\toff\n"); got == nil || len(got) != 0 {
		t.Errorf("no encrypted datasets: want an empty list, got %#v", got)
	}
}
