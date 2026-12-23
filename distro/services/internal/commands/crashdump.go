package commands

import (
	"errors"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// KindCrashDumps is whether the kernel saves crash dumps: Absent when
// it doesn't; otherwise the PEM public key they're encrypted to, or ""
// for unencrypted dumps, which these commands never turn on.
const KindCrashDumps = "crashdumps"

type crashDumpsHandler struct{ sys system.System }

func (h crashDumpsHandler) Read(string) (effect.State, error) {
	s, err := h.sys.CrashDumps()
	if err != nil || !s.On {
		return effect.Absent, err
	}
	return effect.Is(s.PublicKey), nil
}

func (h crashDumpsHandler) Apply(_ string, to effect.State) error {
	if !to.Present {
		return h.sys.SetCrashDumps("")
	}
	if to.Value == "" {
		return errors.New("crash dumps are only turned on encrypted")
	}
	return h.sys.SetCrashDumps(to.Value)
}

func (crashDumpsHandler) Describe(_ string, from, to effect.State) string {
	switch {
	case !to.Present:
		return "Stop saving crash dumps"
	case from.Present && from.Value != "":
		return "Encrypt crash dumps to the key " + system.DumpKeyFingerprint(to.Value) +
			" in place of " + system.DumpKeyFingerprint(from.Value)
	default:
		return "Save crash dumps, encrypted to the key " + system.DumpKeyFingerprint(to.Value)
	}
}

// Undo never turns on unencrypted dumps, which someone set up by hand.
func (crashDumpsHandler) CanRestore(from, to effect.State) bool {
	return !from.Present || from.Value != ""
}

const dumpsOpenWith = "Only the private key opens a dump: savecore(8) keeps it in /var/crash as " +
	"vmcore_encrypted.N with key.N, and on the computer with the private key " +
	"'decryptcore -p PRIVATE.pem -k key.N -i vmcore_encrypted.N -o vmcore.N' opens it."

func crashDumpCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "crash-dumps status",
				Summary: "Show whether the computer saves its memory when it crashes",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				s, err := sys.CrashDumps()
				if err != nil {
					return nil, err
				}
				var text string
				switch {
				case !s.On:
					text = "Crash dumps are off: nothing is saved when the computer crashes."
				case s.PublicKey == "":
					text = "Crash dumps are on and not encrypted, so a dump can hold the keys of unlocked home folders.\n" +
						"Encrypt them with 'ut crash-dumps on PUBLIC-KEY', or turn them off with 'ut crash-dumps off'."
				default:
					text = "Crash dumps are on, encrypted to the key " + system.DumpKeyFingerprint(s.PublicKey) + ".\n" + dumpsOpenWith
				}
				type out struct {
					On          bool   `json:"on"`
					Encrypted   bool   `json:"encrypted"`
					Fingerprint string `json:"fingerprint,omitempty"`
				}
				return &core.Result{Text: text, Data: out{s.On, s.PublicKey != "", system.DumpKeyFingerprint(s.PublicKey)}}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name: "crash-dumps on",
				Summary: "Save the computer's memory when it crashes, encrypted to a public key, " +
					"to find out why",
				Args: []registry.Arg{
					{Name: "public-key", Kind: registry.File, Required: true, Positional: true,
						Help: "an RSA public key in PEM form, made on another computer, which keeps the private key; " +
							"for example: openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:4096 -out dump-private.pem, " +
							"then openssl pkey -in dump-private.pem -pubout -out dump-public.pem"},
				},
				// A dump holds whatever was in memory, keys included.
				Tier:    registry.TierSecurity,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				key, err := system.CheckDumpKey(a.String("public-key"))
				if err != nil {
					return nil, core.Usage("Give a public key file made with openssl, as 'ut help crash-dumps on' shows.",
						"That isn't a key crash dumps can be encrypted to: %v.", err)
				}
				fp := system.DumpKeyFingerprint(key)
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindCrashDumps, Target: "kernel", To: effect.Is(key)}},
					Done:      "Turned on crash dumps, encrypted to the key " + fp,
					Note:      dumpsOpenWith + "\nTurn them off again once you've found the problem: ut crash-dumps off",
					Unchanged: "Crash dumps are already encrypted to the key " + fp + ".",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "crash-dumps off",
				Summary: "Stop saving the computer's memory when it crashes",
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindCrashDumps, Target: "kernel", To: effect.Absent}},
					Done:      "Turned off crash dumps",
					Unchanged: "Crash dumps are already off.",
				}, nil
			},
		},
	}
}
