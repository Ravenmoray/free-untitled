// Package commands defines the commands the services offer, and the
// kinds of effect they make.
package commands

import (
	"fmt"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Effect kinds.
const (
	KindRC       = "rc"       // an /etc/rc.conf variable
	KindHostname = "hostname" // the running host name
	KindRunning  = "running"  // whether a service is running
	KindSnapshot = "snapshot" // whether a ZFS snapshot exists
)

// Effects returns the handlers for every kind of effect.
func Effects(sys system.System) effect.Set {
	return effect.Set{
		KindRC:       rcHandler{sys},
		KindHostname: hostnameHandler{sys},
		KindRunning:  runningHandler{sys},
		KindSnapshot: snapshotHandler{sys},
		KindUser:     userHandler{sys},
		KindMember:   memberHandler{sys},
		KindPassword: passwordHandler{sys},
		KindHome:     homeHandler{sys},

		KindIPv4:      ipv4Handler{sys},
		KindDNS:       dnsHandler{sys},
		KindWifiNet:   wifiNetHandler{sys},
		KindWifiPower: wifiPowerHandler{sys},

		KindBootEnv:  bootEnvHandler{sys},
		KindNextBoot: nextBootHandler{sys},

		KindHomeEncryption:      homeEncryptionHandler{sys},
		KindHomeLock:            homeLockHandler{sys},
		KindHomeEncryptAtSignIn: homeRequestHandler{sys},
		KindHomeRecoveryKey:     homeRecoveryKeyHandler{sys},
		KindHomeRecoveryCheck:   homeRecoveryCheckHandler{sys},

		KindTimeZone: timeZoneHandler{sys},
		KindKeyboard: keyboardHandler{sys},
		KindSetup:    setupHandler{sys},

		KindCrashDumps:  crashDumpsHandler{sys},
		KindSSHKeys:     sshKeysHandler{sys},
		KindSSHHomeFile: sshHomeFileHandler{sys},
	}
}

type rcHandler struct{ sys system.System }

func (h rcHandler) Read(name string) (effect.State, error) {
	v, set, err := h.sys.RCGet(name)
	if err != nil || !set {
		return effect.Absent, err
	}
	return effect.Is(v), nil
}

func (h rcHandler) Apply(name string, to effect.State) error {
	if !to.Present {
		return h.sys.RCUnset(name)
	}
	return h.sys.RCSet(name, to.Value)
}

func (rcHandler) Describe(name string, from, to effect.State) string {
	switch {
	case !to.Present:
		return fmt.Sprintf("Remove %s from /etc/rc.conf", name)
	case !from.Present:
		return fmt.Sprintf("Set %s to %q in /etc/rc.conf", name, to.Value)
	default:
		return fmt.Sprintf("Change %s from %q to %q in /etc/rc.conf", name, from.Value, to.Value)
	}
}

func (rcHandler) CanRestore(from, to effect.State) bool { return true }

type hostnameHandler struct{ sys system.System }

func (h hostnameHandler) Read(string) (effect.State, error) {
	name, err := h.sys.Hostname()
	return effect.Is(name), err
}

func (h hostnameHandler) Apply(_ string, to effect.State) error {
	return h.sys.SetHostname(to.Value)
}

func (hostnameHandler) Describe(_ string, from, to effect.State) string {
	return fmt.Sprintf("Rename the running system from %q to %q", from.Value, to.Value)
}

func (hostnameHandler) CanRestore(from, to effect.State) bool { return to.Present }

// runningHandler's state is Present when the service is running.
type runningHandler struct{ sys system.System }

func (h runningHandler) Read(service string) (effect.State, error) {
	up, err := h.sys.ServiceRunning(service)
	if err != nil || !up {
		return effect.Absent, err
	}
	return effect.Is(""), nil
}

func (h runningHandler) Apply(service string, to effect.State) error {
	if to.Present {
		return h.sys.StartService(service)
	}
	return h.sys.StopService(service)
}

func (runningHandler) Describe(service string, from, to effect.State) string {
	if to.Present {
		return "Start " + service
	}
	return "Stop " + service
}

func (runningHandler) CanRestore(from, to effect.State) bool { return true }

// snapshotHandler's state is Present, with the label as its value, when
// the snapshot exists.
type snapshotHandler struct{ sys system.System }

func (h snapshotHandler) Read(name string) (effect.State, error) {
	dataset, _, _ := cut(name, "@")
	snaps, err := h.sys.Snapshots(dataset)
	if err != nil {
		return effect.Absent, err
	}
	for _, s := range snaps {
		if s.Name == name {
			return effect.Is(s.Label), nil
		}
	}
	return effect.Absent, nil
}

func (h snapshotHandler) Apply(name string, to effect.State) error {
	if to.Present {
		return h.sys.CreateSnapshot(name, to.Value)
	}
	return h.sys.DestroySnapshot(name)
}

// Snapshots belong to the pool, so every version of the system sees them.
func (snapshotHandler) SharedByVersions() bool { return true }

func (snapshotHandler) Describe(name string, from, to effect.State) string {
	if to.Present {
		return "Create snapshot " + name
	}
	return "Delete snapshot " + name
}

// A deleted snapshot can't be brought back with its contents, and a
// label can't be changed in place by this handler.
func (snapshotHandler) CanRestore(from, to effect.State) bool {
	return !to.Present
}
