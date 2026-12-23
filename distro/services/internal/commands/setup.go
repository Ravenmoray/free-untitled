package commands

import (
	"fmt"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// setupSteps returns the assistant's steps for the computer as it is:
// Wi-Fi only with Wi-Fi hardware, remote sign-in only while it's off.
func setupSteps(sys system.System) ([]protocol.SetupStep, error) {
	var steps []protocol.SetupStep

	kb, err := sys.Keyboard()
	if err != nil {
		return nil, err
	}
	steps = append(steps, protocol.SetupStep{
		ID: "keyboard", Title: "Keyboard",
		Explain: "Choose the layout that matches your keyboard.",
		Command: "system set-keyboard",
		Fields: []protocol.SetupField{{Arg: "layout", Prompt: "Keyboard layout", Default: kb,
			Choices: "system keyboards", ChoiceKey: "id"}},
		Current: keyboardName(kb),
	})

	if w, err := findWifiIface(sys); err == nil {
		st, _ := sys.WifiStatus(w.iface)
		step := protocol.SetupStep{
			ID: "wifi", Title: "Wi-Fi",
			Explain:    "Connect to a wireless network.  A computer with a network cable can skip this.",
			Ask:        "Connect to a Wi-Fi network now?",
			AskDefault: true,
			Command:    "wifi join",
			Fields: []protocol.SetupField{
				{Arg: "network", Prompt: "Network", Choices: "wifi scan", ChoiceKey: "ssid"},
				{Arg: "password", Prompt: "The network's password (nothing for an open network)", Secret: true, Optional: true},
			},
		}
		if st.Connected() {
			step.Current = "Connected to " + st.SSID
			step.Ask, step.AskDefault = "Connect to another network?", false
		} else if _, iface, _ := sys.DefaultRoute(); iface != "" {
			step.Current = "Connected with a cable"
			step.AskDefault = false
		}
		steps = append(steps, step)
	}

	zone, err := sys.TimeZone()
	if err != nil {
		return nil, err
	}
	if zone == "" {
		zone = "UTC"
	}
	steps = append(steps, protocol.SetupStep{
		ID: "timezone", Title: "Time zone",
		Explain: "Choose where you are, so the clock shows your time.",
		Command: "system set-timezone",
		Fields: []protocol.SetupField{{Arg: "zone", Prompt: "Time zone", Default: zone,
			Choices: "system timezones", ChoiceKey: "name", Search: true}},
		Current: zone,
	})

	account := protocol.SetupStep{
		ID: "account", Title: "Your account",
		Explain: "Create the account you'll sign in with.  It's an administrator: it can change " +
			"the computer's settings and add accounts for other people.",
		Command: "user add",
		Fields: []protocol.SetupField{
			{Arg: "full-name", Prompt: "Your full name"},
			{Arg: "name", Prompt: "Account name", Suggest: "user suggest-name", SuggestFrom: "full-name"},
			{Arg: "password", Prompt: "Password", Secret: true, Twice: true},
			{Arg: "admin", Value: "true"},
		},
	}
	list, err := admins(sys)
	if err != nil {
		return nil, err
	}
	if len(list) > 0 {
		account.Current = "Administrators: " + strings.Join(list, ", ")
		account.Ask = "There's an administrator account already.  Create another account?"
	}
	steps = append(steps, account)

	steps = append(steps, protocol.SetupStep{
		ID: "encryption", Title: "Encryption",
		Explain: "Encrypting your home folder keeps your files private if the computer is lost " +
			"or stolen.  You'll get a recovery key to write down: it opens your files if you " +
			"forget your password.",
		Ask:        "Encrypt your home folder?",
		AskDefault: true,
		Command:    "encryption on",
		Fields: []protocol.SetupField{
			{Arg: "name", From: "account.name"},
			{Arg: "password", From: "account.password"},
		},
		Pause:    "Write the recovery key down and keep it somewhere safe, away from the computer.",
		TypeBack: "recovery_key",
	})

	host, err := sys.Hostname()
	if err != nil {
		return nil, err
	}
	steps = append(steps, protocol.SetupStep{
		ID: "name", Title: "Computer name",
		Explain: "The name other computers on the network know this one by.",
		Command: "system rename",
		Fields:  []protocol.SetupField{{Arg: "name", Prompt: "Computer name", Default: host}},
		Current: host,
	})

	if ssh, err := status(sys, "sshd"); err == nil && !ssh.Enabled {
		steps = append(steps, protocol.SetupStep{
			ID: "remote", Title: "Remote sign-in",
			Explain: "Remote sign-in (SSH) lets people with an account here sign in over the " +
				"network.  Leave it off unless you need it; you can turn it on later.",
			Ask:     "Turn on remote sign-in?",
			Command: "service enable", Then: []string{"service start"},
			Fields: []protocol.SetupField{{Arg: "name", Value: "sshd"}},
		})
	}

	steps = append(steps, protocol.SetupStep{
		ID: "updates", Title: "Software updates",
		Explain:    "See whether newer software is available.",
		Ask:        "Check for updates now?",
		AskDefault: true,
		Command:    "update check",
	})
	return steps, nil
}

func setupCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "setup status",
				Summary: "Say whether the computer has been set up",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				done, err := sys.SetupDone()
				if err != nil {
					return nil, err
				}
				text := "The computer is set up."
				if !done {
					text = fmt.Sprintf("The computer isn't set up yet.  Run: %s setup", core.CLIName)
				}
				return &core.Result{Text: text, Data: map[string]bool{"done": done}}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "setup steps",
				Summary: "List the setup assistant's steps, as the console and desktop show them",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				steps, err := setupSteps(sys)
				if err != nil {
					return nil, err
				}
				var lines []string
				for i, s := range steps {
					line := fmt.Sprintf("%d. %s: %s", i+1, s.Title, s.Command)
					if s.Current != "" {
						line += "  (" + s.Current + ")"
					}
					lines = append(lines, line)
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: steps}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "setup finish",
				Summary: "Finish setting up, so the computer shows the sign-in screen",
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				list, err := admins(sys)
				if err != nil {
					return nil, err
				}
				if len(list) == 0 {
					return nil, core.Usage(fmt.Sprintf("Create one first: %s user add NAME --admin --password", core.CLIName),
						"Nobody could sign in to change settings: there's no administrator account.")
				}
				intents := []core.Intent{{Kind: KindSetup, Target: "setup", To: effect.Is("")}}
				note := "The console and the desktop show the sign-in screen from now on."
				// root is locked once someone can act as root
				// without it: an administrator with a password,
				// which doas asks for.
				if pw, err := sys.Password("root"); err != nil {
					return nil, err
				} else if pw != "locked" && pw != "" {
					withPassword := ""
					for _, name := range list {
						if apw, err := sys.Password(name); err != nil {
							return nil, err
						} else if strings.HasPrefix(apw, "fp:") {
							withPassword = name
							break
						}
					}
					if withPassword != "" {
						intents = append([]core.Intent{{Kind: KindPassword, Target: "root", To: effect.Is("locked")}}, intents...)
						note += fmt.Sprintf(" root is locked: administrators such as %s run commands as root with doas, or sudo, and their own password.", withPassword)
					} else {
						note += fmt.Sprintf(" root isn't locked, as no administrator has a password to run commands as root with. Give one a password, then lock root: %s setup finish", core.CLIName)
					}
				}
				return &core.Plan{
					Intents:   intents,
					Done:      "The computer is set up",
					Note:      note,
					Unchanged: "The computer is set up already.",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "setup restart",
				Summary: "Show the setup assistant again, in place of the sign-in screen",
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindSetup, Target: "setup", To: effect.Absent}},
					Done:      "The setup assistant will run again",
					Note:      "The console shows it once nobody is signed in there.",
					Unchanged: "The setup assistant hasn't finished yet.",
				}, nil
			},
		},
	}
}
