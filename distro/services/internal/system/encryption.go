package system

import (
	"bufio"
	"sort"
	"strings"
)

// Encryption is how this computer's disks are encrypted.  Its lists are
// empty rather than nil, so JSON shows [] for "none".  FreeBSD has
// two ways: GELI encrypts a whole disk partition below ZFS, and ZFS can
// encrypt datasets itself.  The loader can't read datasets ZFS encrypts,
// so the system itself is only ever encrypted with GELI.
type Encryption struct {
	// Pool is the ZFS pool the system starts from.
	Pool string `json:"pool"`
	// Devices are the pool's disks, as /dev paths.  A GELI-encrypted one
	// ends in ".eli".
	Devices []string `json:"devices"`
	// Datasets are the datasets ZFS encrypts.
	Datasets []EncryptedDataset `json:"datasets"`
	// Swap lists the swap devices.  A GELI-encrypted one ends in ".eli".
	Swap []string `json:"swap"`
}

// EncryptedDataset is a dataset that ZFS encrypts.
type EncryptedDataset struct {
	Name       string `json:"name"`
	Mountpoint string `json:"mountpoint"`
	// Root is the dataset whose key unlocks this one.
	Root string `json:"root"`
	// Unlocked is true when the key is loaded, so the files can be read.
	Unlocked bool `json:"unlocked"`
}

// Encrypted reports whether a device path is a GELI provider.
func Encrypted(dev string) bool { return strings.HasSuffix(dev, ".eli") }

// parsePoolDevices picks the device paths out of "zpool status -P"
// output: every word in the config section that starts with /dev/.
func parsePoolDevices(out string) []string {
	devs := []string{}
	inConfig := false
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "config:"):
			inConfig = true
			continue
		case strings.HasPrefix(trimmed, "errors:"):
			inConfig = false
		}
		if !inConfig {
			continue
		}
		f := strings.Fields(trimmed)
		if len(f) > 0 && strings.HasPrefix(f[0], "/dev/") {
			devs = append(devs, f[0])
		}
	}
	return devs
}

// parseEncryptedDatasets reads "zfs get -H -p -o name,property,value
// encryption,keystatus,encryptionroot,mountpoint" output and returns the
// datasets whose encryption isn't off, sorted by name.
func parseEncryptedDatasets(out string) []EncryptedDataset {
	props := map[string]map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Split(sc.Text(), "\t")
		if len(f) != 3 {
			continue
		}
		if props[f[0]] == nil {
			props[f[0]] = map[string]string{}
		}
		props[f[0]][f[1]] = f[2]
	}
	list := []EncryptedDataset{}
	for name, p := range props {
		if enc := p["encryption"]; enc == "" || enc == "off" || enc == "-" {
			continue
		}
		list = append(list, EncryptedDataset{
			Name:       name,
			Mountpoint: p["mountpoint"],
			Root:       p["encryptionroot"],
			Unlocked:   p["keystatus"] == "available",
		})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}

// parseSwap reads "swapctl -l" output.
func parseSwap(out string) []string {
	devs := []string{}
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) > 0 && strings.HasPrefix(f[0], "/dev/") {
			devs = append(devs, f[0])
		}
	}
	return devs
}
