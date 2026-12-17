package commands

import (
	"fmt"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// ---- encryption ---------------------------------------------------------
//
// Only reading for now.  How encryption is turned on (the whole disk with
// GELI when installing, or home folders with ZFS) is still to be decided;
// see DESIGN.md.

func encryptionCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "encryption status",
				Summary: "Show whether the disk, home folders and swap are encrypted",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				e, err := sys.DiskEncryption()
				if err != nil {
					return nil, err
				}
				return &core.Result{Text: describeEncryption(e), Data: e}, nil
			},
		},
	}
}

func describeEncryption(e system.Encryption) string {
	var lines []string
	var on, off []string
	for _, d := range e.Devices {
		name := strings.TrimPrefix(d, "/dev/")
		if system.Encrypted(d) {
			on = append(on, strings.TrimSuffix(name, ".eli"))
		} else {
			off = append(off, name)
		}
	}
	switch {
	case len(off) == 0 && len(on) > 0:
		lines = append(lines, fmt.Sprintf("The startup disk is encrypted: GELI protects %s, so it can't be read without its passphrase or key.", strings.Join(on, ", ")))
	case len(on) > 0:
		lines = append(lines, fmt.Sprintf("Only part of the startup disk is encrypted: GELI protects %s, but not %s.", strings.Join(on, ", "), strings.Join(off, ", ")))
	default:
		lines = append(lines, "The startup disk isn't encrypted, so anyone who has the disk can read its files.")
	}

	if len(e.Datasets) > 0 {
		lines = append(lines, "Encrypted folders:")
		for _, d := range e.Datasets {
			where := d.Mountpoint
			if !strings.HasPrefix(where, "/") {
				where = d.Name
			}
			state := "locked"
			if d.Unlocked {
				state = "unlocked"
			}
			lines = append(lines, fmt.Sprintf("  %-28s %s", where, state))
		}
	}

	var plain []string
	for _, s := range e.Swap {
		if !system.Encrypted(s) {
			plain = append(plain, strings.TrimPrefix(s, "/dev/"))
		}
	}
	switch {
	case len(e.Swap) == 0:
	case len(plain) == 0:
		lines = append(lines, "Swap is encrypted.")
	default:
		lines = append(lines, fmt.Sprintf("Swap (%s) isn't encrypted, so what memory writes there can be read from the disk.", strings.Join(plain, ", ")))
	}
	return strings.Join(lines, "\n")
}
