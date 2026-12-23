package commands

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/effect"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Effect kinds for the region settings and the setup assistant.
const (
	KindTimeZone = "timezone" // the time zone; Absent is UTC with no zone set
	KindKeyboard = "keyboard" // the keyboard layout's ID
	KindSetup    = "setup"    // Present once the setup assistant has finished
)

type timeZoneHandler struct{ sys system.System }

func (h timeZoneHandler) Read(string) (effect.State, error) {
	zone, err := h.sys.TimeZone()
	if err != nil || zone == "" {
		return effect.Absent, err
	}
	return effect.Is(zone), nil
}

func (h timeZoneHandler) Apply(_ string, to effect.State) error {
	if !to.Present {
		return h.sys.SetTimeZone("")
	}
	return h.sys.SetTimeZone(to.Value)
}

func (timeZoneHandler) Describe(_ string, from, to effect.State) string {
	name := func(s effect.State) string {
		if !s.Present {
			return "UTC"
		}
		return s.Value
	}
	return fmt.Sprintf("Change the time zone from %s to %s", name(from), name(to))
}

func (timeZoneHandler) CanRestore(from, to effect.State) bool { return true }

type keyboardHandler struct{ sys system.System }

func (h keyboardHandler) Read(string) (effect.State, error) {
	id, err := h.sys.Keyboard()
	return effect.Is(id), err
}

func (h keyboardHandler) Apply(_ string, to effect.State) error {
	return h.sys.SetKeyboard(to.Value)
}

func (keyboardHandler) Describe(_ string, from, to effect.State) string {
	return fmt.Sprintf("Change the keyboard layout from %s to %s",
		keyboardName(from.Value), keyboardName(to.Value))
}

func (keyboardHandler) CanRestore(from, to effect.State) bool { return to.Present }

func keyboardName(id string) string {
	if k, ok := system.FindKeyboard(id); ok {
		return k.Name
	}
	return id
}

type setupHandler struct{ sys system.System }

func (h setupHandler) Read(string) (effect.State, error) {
	done, err := h.sys.SetupDone()
	if err != nil || !done {
		return effect.Absent, err
	}
	return effect.Is(""), nil
}

func (h setupHandler) Apply(_ string, to effect.State) error {
	return h.sys.SetSetupDone(to.Present)
}

func (setupHandler) Describe(_ string, from, to effect.State) string {
	if to.Present {
		return "Mark the computer as set up, so it shows the sign-in screen"
	}
	return "Show the setup assistant again, in place of the sign-in screen"
}

func (setupHandler) CanRestore(from, to effect.State) bool { return true }

// ---- system: time zone and keyboard ----------------------------------------

// zoneChoice is a time zone as the choices list it.
type zoneChoice struct {
	system.TimeZone
	Label string `json:"label"`
}

func zoneLabel(z system.TimeZone) string {
	place := strings.ReplaceAll(z.Name, "_", " ")
	if len(z.Countries) == 0 {
		return place
	}
	return place + " (" + strings.Join(z.Countries, ", ") + ")"
}

// matchZones finds the zones whose name or countries contain the words
// searched for, in any order, ignoring case; "new york" finds
// America/New_York.
func matchZones(zones []system.TimeZone, search string) []system.TimeZone {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(search, "_", " ")))
	var out []system.TimeZone
	for _, z := range zones {
		hay := strings.ToLower(strings.ReplaceAll(z.Name, "_", " ") + " " + strings.Join(z.Countries, " "))
		if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) }) {
			out = append(out, z)
		}
	}
	return out
}

type keyboardChoice struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Label string `json:"label"`
}

func regionCommands(sys system.System) []*core.Command {
	return []*core.Command{
		{
			Spec: registry.Spec{
				Name:    "system timezones",
				Summary: "List the time zones, or those that match a place or country",
				Args: []registry.Arg{
					{Name: "search", Kind: registry.String, Positional: true,
						Help: "a city, region or country, such as london or brazil"},
				},
				Tier: registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				zones, err := sys.TimeZones()
				if err != nil {
					return nil, err
				}
				if s := a.String("search"); s != "" {
					zones = matchZones(zones, s)
				}
				rows := []zoneChoice{}
				var lines []string
				for _, z := range zones {
					rows = append(rows, zoneChoice{z, zoneLabel(z)})
					lines = append(lines, strings.TrimRight(fmt.Sprintf("%-32s %s", z.Name, strings.Join(z.Countries, ", ")), " "))
				}
				if len(rows) == 0 {
					return &core.Result{Text: fmt.Sprintf("No time zone matches %q.", a.String("search")), Data: rows}, nil
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: rows}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "system set-timezone",
				Summary: "Change the time zone",
				Args: []registry.Arg{
					{Name: "zone", Kind: registry.String, Required: true, Positional: true,
						Help: "the time zone, such as Europe/London; see 'system timezones'"},
				},
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				zone := a.String("zone")
				zones, err := sys.TimeZones()
				if err != nil {
					return nil, err
				}
				if !slices.ContainsFunc(zones, func(z system.TimeZone) bool { return z.Name == zone }) {
					fix := fmt.Sprintf("Run '%s system timezones' to see them.", core.CLIName)
					if m := matchZones(zones, zone); len(m) > 0 && len(m) <= 5 {
						var names []string
						for _, z := range m {
							names = append(names, z.Name)
						}
						fix = "Did you mean " + strings.Join(names, " or ") + "?"
					}
					return nil, core.Usage(fix, "There's no time zone called %q.", zone)
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindTimeZone, Target: "localtime", To: effect.Is(zone)}},
					Done:      "Changed the time zone to " + zone,
					Unchanged: "The time zone is already " + zone + ".",
				}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "system keyboards",
				Summary: "List the keyboard layouts",
				Tier:    registry.TierRead,
			},
			Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
				rows := []keyboardChoice{}
				var lines []string
				for _, k := range system.KeyboardLayouts {
					rows = append(rows, keyboardChoice{k.ID, k.Name, k.Name})
					lines = append(lines, fmt.Sprintf("%-10s %s", k.ID, k.Name))
				}
				return &core.Result{Text: strings.Join(lines, "\n"), Data: rows}, nil
			},
		},
		{
			Spec: registry.Spec{
				Name:    "system set-keyboard",
				Summary: "Change the keyboard layout, at the console and on the desktop",
				Args: []registry.Arg{
					{Name: "layout", Kind: registry.String, Required: true, Positional: true,
						Help: "the layout, such as gb or de; see 'system keyboards'"},
				},
				Tier:    registry.TierSystem,
				Changes: true,
			},
			Plan: func(ctx *core.Context, a core.Args) (*core.Plan, error) {
				id := a.String("layout")
				k, ok := system.FindKeyboard(id)
				if !ok {
					return nil, core.Usage(fmt.Sprintf("Run '%s system keyboards' to see them.", core.CLIName),
						"There's no keyboard layout %q.", id)
				}
				return &core.Plan{
					Intents:   []core.Intent{{Kind: KindKeyboard, Target: "keyboard", To: effect.Is(k.ID)}},
					Done:      "Changed the keyboard layout to " + k.Name,
					Note:      "The desktop uses it from the next sign-in.",
					Unchanged: "The keyboard layout is already " + k.Name + ".",
				}, nil
			},
		},
	}
}

// ---- user suggest-name ----------------------------------------------------

// suggestUserName makes an account name from a person's name: their
// first name in lower case, then first name and last initial, then
// first and last names, then numbers, until one is free.
func suggestUserName(full string, taken func(string) bool) string {
	var words []string
	for _, w := range strings.Fields(full) {
		if w = asciiLower(w); w != "" {
			words = append(words, w)
		}
	}
	if len(words) == 0 {
		words = []string{"user"}
	}
	first := words[0]
	if first[0] >= '0' && first[0] <= '9' {
		first = "u" + first
	}
	tries := []string{first}
	if len(words) > 1 {
		last := words[len(words)-1]
		tries = append(tries, first+last[:1], first+last)
	}
	for _, t := range tries {
		if len(t) > 32 {
			t = t[:32]
		}
		if !taken(t) {
			return t
		}
	}
	for n := 2; ; n++ {
		t := fmt.Sprintf("%.30s%d", first, n)
		if !taken(t) {
			return t
		}
	}
}

// asciiLower keeps the letters and digits of a word, in lower case,
// with common accented letters written without their accents.
func asciiLower(w string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(w) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r > unicode.MaxASCII:
			if plain, ok := unaccented[r]; ok {
				b.WriteString(plain)
			}
		}
	}
	return b.String()
}

var unaccented = func() map[rune]string {
	m := map[rune]string{'ß': "ss", 'æ': "ae", 'œ': "oe", 'ø': "o", 'ł': "l", 'đ': "d", 'þ': "th"}
	for plain, accented := range map[string]string{
		"a": "àáâãäåāăą", "c": "çćčĉ", "e": "èéêëēĕėęě", "i": "ìíîïĩīĭį",
		"n": "ñńňņ", "o": "òóôõöōŏő", "u": "ùúûüũūŭůűų", "y": "ýÿ",
		"s": "śšşŝ", "z": "źżž", "g": "ğĝ", "r": "řŕ", "t": "ťţ", "d": "ď", "l": "ĺľļ",
	} {
		for _, r := range accented {
			m[r] = plain
		}
	}
	return m
}()

func suggestNameCommand(sys system.System) *core.Command {
	return &core.Command{
		Spec: registry.Spec{
			Name:    "user suggest-name",
			Summary: "Suggest a free account name for a person",
			Args: []registry.Arg{
				{Name: "full-name", Kind: registry.String, Required: true, Positional: true,
					Help: "the person's name, such as \"Ada Lovelace\""},
			},
			Tier: registry.TierRead,
		},
		Query: func(ctx *core.Context, a core.Args) (*core.Result, error) {
			users, err := sys.Users()
			if err != nil {
				return nil, err
			}
			name := suggestUserName(a.String("full-name"), func(n string) bool {
				return slices.ContainsFunc(users, func(u system.User) bool { return u.Name == n })
			})
			return &core.Result{Text: name, Data: map[string]string{"name": name}}, nil
		},
	}
}
