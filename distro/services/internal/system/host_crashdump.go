package system

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// dumpOff reports whether an rc.conf dumpdev value means no dumps.
func dumpOff(dumpdev string) bool {
	return dumpdev == "" || strings.EqualFold(dumpdev, "NO")
}

// dumpKeyFlag finds the file given to dumpon_flags' -k.
func dumpKeyFlag(flags string) (string, bool) {
	f := strings.Fields(flags)
	for i := 0; i+1 < len(f); i++ {
		if f[i] == "-k" {
			return f[i+1], true
		}
	}
	return "", false
}

func (h *Host) CrashDumps() (CrashDumpSettings, error) {
	dev, _, err := h.RCGet("dumpdev")
	if err != nil || dumpOff(dev) {
		return CrashDumpSettings{}, err
	}
	flags, _, err := h.RCGet("dumpon_flags")
	if err != nil {
		return CrashDumpSettings{}, err
	}
	path, ok := dumpKeyFlag(flags)
	if !ok {
		return CrashDumpSettings{On: true}, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return CrashDumpSettings{}, err
	}
	return CrashDumpSettings{On: true, PublicKey: string(b)}, nil
}

func (h *Host) SetCrashDumps(publicKey string) error {
	if publicKey == "" {
		return h.crashDumpsOff()
	}
	key, err := CheckDumpKey(publicKey)
	if err != nil {
		return err
	}
	// What to put back if dumpon can't use the settings.
	oldDev, hadDev, err := h.RCGet("dumpdev")
	if err != nil {
		return err
	}
	oldFlags, hadFlags, err := h.RCGet("dumpon_flags")
	if err != nil {
		return err
	}
	oldKey, err := os.ReadFile(h.DumpKey)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	restore := func() {
		restoreRC(h, "dumpdev", oldDev, hadDev)
		restoreRC(h, "dumpon_flags", oldFlags, hadFlags)
		if oldKey != nil {
			writeFileSync(h.DumpKey, oldKey, 0o644)
		} else {
			os.Remove(h.DumpKey)
		}
	}

	if err := os.MkdirAll(filepath.Dir(h.DumpKey), 0o755); err != nil {
		return err
	}
	tmp := h.DumpKey + ".new"
	if err := writeFileSync(tmp, []byte(key), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, h.DumpKey); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := h.RCSet("dumpon_flags", "-k "+h.DumpKey); err != nil {
		restore()
		return err
	}
	if err := h.RCSet("dumpdev", "AUTO"); err != nil {
		restore()
		return err
	}
	// The rc script picks the swap partition and gives dumpon the key.
	if _, err := run("service", "dumpon", "start"); err != nil {
		restore()
		var ce *CommandError
		if errors.As(err, &ce) && strings.Contains(ce.Message, "No suitable dump device") {
			return ErrNoDumpDevice
		}
		return err
	}
	return nil
}

// ErrNoDumpDevice means there's no swap partition to save a dump in.
var ErrNoDumpDevice = errors.New("there's no swap partition, which is where a crash dump is saved")

func (h *Host) crashDumpsOff() error {
	// Stop the running kernel saving dumps, then the settings that
	// would turn them on again at the next start.
	if _, err := run("dumpon", "off"); err != nil {
		return err
	}
	if err := h.RCSet("dumpdev", "NO"); err != nil {
		return err
	}
	if _, set, err := h.RCGet("dumpon_flags"); err != nil {
		return err
	} else if set {
		if err := h.RCUnset("dumpon_flags"); err != nil {
			return err
		}
	}
	if err := os.Remove(h.DumpKey); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// restoreRC puts back a value RCGet read.  RCGet also reads
// /etc/defaults/rc.conf, where dumpon_flags is "", and an empty value
// is the same as none, so that one is removed rather than written.
func restoreRC(h *Host, name, value string, set bool) {
	if set && value != "" {
		h.RCSet(name, value)
	} else {
		h.RCUnset(name)
	}
}
