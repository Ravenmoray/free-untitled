package cli

import (
	"reflect"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/registry"
)

var specs = []registry.Spec{
	{Name: "service list", Args: []registry.Arg{{Name: "enabled", Kind: registry.Bool}}},
	{Name: "service enable", Args: []registry.Arg{{Name: "name", Kind: registry.String, Required: true, Positional: true}}},
	{Name: "snapshot create", Args: []registry.Arg{
		{Name: "label", Kind: registry.String, Positional: true},
		{Name: "dataset", Kind: registry.String},
	}},
	{Name: "undo", Args: []registry.Arg{{Name: "change", Kind: registry.Int, Required: true, Positional: true}}},
}

func TestSplitOptions(t *testing.T) {
	o, rest, err := SplitOptions([]string{"service", "--dry-run", "enable", "--reason", "why not", "sshd", "--json", "--confirm"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.DryRun || !o.JSON || !o.Confirm || o.Reason != "why not" {
		t.Fatalf("options = %+v", o)
	}
	if want := []string{"service", "enable", "sshd"}; !reflect.DeepEqual(rest, want) {
		t.Fatalf("rest = %q, want %q", rest, want)
	}
	if _, _, err := SplitOptions([]string{"--reason"}); err == nil {
		t.Fatal("--reason without a value should fail")
	}
	_, rest, _ = SplitOptions([]string{"snapshot", "create", "--", "--json"})
	if want := []string{"snapshot", "create", "--json"}; !reflect.DeepEqual(rest, want) {
		t.Fatalf("after --, rest = %q, want %q", rest, want)
	}
}

func TestMatch(t *testing.T) {
	s, rest, ok := Match(specs, []string{"service", "enable", "sshd"})
	if !ok || s.Name != "service enable" || !reflect.DeepEqual(rest, []string{"sshd"}) {
		t.Fatalf("got %q %q %v", s.Name, rest, ok)
	}
	if _, _, ok := Match(specs, []string{"service"}); ok {
		t.Fatal("an area alone isn't a command")
	}
	if _, _, ok := Match(specs, []string{"services", "list"}); ok {
		t.Fatal("matched a misspelled area")
	}
}

func TestParseArgs(t *testing.T) {
	snap := specs[2]
	got, err := ParseArgs(snap, []string{"Before the beta", "--dataset", "zroot/data"})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"label": "Before the beta", "dataset": "zroot/data"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	got, _ = ParseArgs(snap, []string{"--dataset=zroot/data"})
	if got["dataset"] != "zroot/data" {
		t.Fatalf("--name=value: got %v", got)
	}
	got, _ = ParseArgs(specs[0], []string{"--enabled"})
	if got["enabled"] != "true" {
		t.Fatalf("bool flag: got %v", got)
	}
	for _, bad := range [][]string{{"--nosuch"}, {"one", "two"}, {"--dataset"}} {
		if _, err := ParseArgs(snap, bad); err == nil {
			t.Errorf("ParseArgs(%q) should fail", bad)
		}
	}
}

func TestUsage(t *testing.T) {
	if got, want := Usage("ut", specs[2]), "ut snapshot create [LABEL] [--dataset DATASET]"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := Usage("ut", specs[1]), "ut service enable NAME"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
