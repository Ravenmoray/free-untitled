package system

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (h *Host) BootEnvs() ([]BootEnv, error) {
	out, err := run("bectl", "list", "-H", "-c", "creation")
	if err != nil {
		if strings.Contains(err.Error(), "libbe_init") {
			return nil, ErrNoBootEnvs
		}
		return nil, err
	}
	return parseBectlList(out, time.Local), nil
}

func (h *Host) CreateBootEnv(name string) error {
	_, err := run("bectl", "create", name)
	return err
}

// UpgradeBootEnv mounts the boot environment and runs pkg upgrade in
// it, with pkg -c, so the packages and their scripts see it as the whole
// system.  pkg may upgrade itself first and stop there, so it runs a
// second time if updates are left.
//
// Unmounting comes last, and a failure there is an error too: the copy
// must not stay mounted, and it can't be deleted while it is.
func (h *Host) UpgradeBootEnv(name string) (err error) {
	out, err := run("bectl", "mount", name)
	if err != nil {
		return err
	}
	mnt := strings.TrimSpace(out)
	defer func() {
		if _, uerr := run("bectl", "umount", name); uerr != nil && err == nil {
			err = fmt.Errorf("couldn't unmount %s after updating it: %w", name, uerr)
		}
	}()
	if !filepath.IsAbs(mnt) {
		return fmt.Errorf("bectl mount printed %q, not a folder", mnt)
	}
	// Package scripts expect /dev.
	dev := filepath.Join(mnt, "dev")
	if _, err := run("mount", "-t", "devfs", "devfs", dev); err != nil {
		return err
	}
	defer func() {
		if _, uerr := run("umount", dev); uerr != nil && err == nil {
			err = fmt.Errorf("couldn't unmount %s after updating: %w", dev, uerr)
		}
	}()
	for range 2 {
		if _, err := run("pkg", "-c", mnt, "upgrade", "-y"); err != nil {
			return err
		}
		out, err := run("pkg", "-c", mnt, "version", "-v", "-R", "-U", "-L", "=")
		if err != nil {
			return err
		}
		if len(parsePkgVersion(out)) == 0 {
			return nil
		}
	}
	return errors.New("pkg upgrade left updates uninstalled")
}

func (h *Host) ActivateBootEnv(name string) error {
	_, err := run("bectl", "activate", name)
	return err
}

func (h *Host) DestroyBootEnv(name string) error {
	// -o also destroys the snapshot it was copied from.
	_, err := run("bectl", "destroy", "-o", name)
	return err
}

func (h *Host) AvailableUpdates(refresh bool) ([]PackageUpdate, error) {
	// pkg -N says whether pkg is set up, without offering to set it up.
	if err := exec.Command("pkg", "-N").Run(); err != nil {
		return nil, ErrNoPackages
	}
	if refresh {
		if _, err := run("pkg", "update", "-q"); err != nil {
			return nil, err
		}
	}
	out, err := run("pkg", "version", "-v", "-R", "-U", "-L", "=")
	if err != nil {
		return nil, err
	}
	return parsePkgVersion(out), nil
}
