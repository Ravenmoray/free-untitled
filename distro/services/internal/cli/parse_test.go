package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestSecretsAreNeverArguments(t *testing.T) {
	spec := registry.Spec{Name: "user set-password", Args: []registry.Arg{
		{Name: "name", Kind: registry.String, Required: true, Positional: true},
		{Name: "password", Kind: registry.Secret, Required: true},
		{Name: "hint", Kind: registry.Secret},
	}}
	for _, argv := range [][]string{
		{"ada", "--password=hunter2"},
		{"ada", "--hint=hunter2"},
	} {
		if _, err := ParseArgs(spec, argv); err == nil {
			t.Errorf("%q: want an error for a secret on the command line", argv)
		}
	}
	// "--password value" must not swallow the value as the password.
	if _, err := ParseArgs(spec, []string{"--password", "hunter2"}); err != nil {
		t.Fatal(err)
	}
	args, err := ParseArgs(spec, []string{"--password", "ada"})
	if err != nil || args["name"] != "ada" || args["password"] != AskSecret {
		t.Fatalf("got %q, %v", args, err)
	}
	if got := SecretsToAsk(spec, map[string]string{"name": "ada"}); len(got) != 1 || got[0].Name != "password" {
		t.Fatalf("want the required password asked for, got %+v", got)
	}
	if got := SecretsToAsk(spec, map[string]string{"hint": AskSecret}); len(got) != 2 {
		t.Fatalf("want both secrets asked for, got %+v", got)
	}
	if u := Usage("ut", spec); u != "ut user set-password NAME [--hint]" {
		t.Fatalf("usage: %q", u)
	}
}

func TestSecretNotNeededWithAnOption(t *testing.T) {
	spec := registry.Spec{Name: "encryption on", Args: []registry.Arg{
		{Name: "name", Kind: registry.String, Required: true, Positional: true},
		{Name: "password", Kind: registry.Secret, Required: true, Unless: "at-sign-in", Help: "The password."},
		{Name: "at-sign-in", Kind: registry.Bool, Help: "Later."},
	}}
	if u := Usage("ut", spec); u != "ut encryption on NAME [--password] [--at-sign-in]" {
		t.Fatalf("usage: %q", u)
	}
	if d := Detail("ut", spec); !strings.Contains(d, "(not needed with --at-sign-in)") {
		t.Fatalf("detail:\n%s", d)
	}
	args, err := ParseArgs(spec, []string{"ada", "--at-sign-in"})
	if err != nil {
		t.Fatal(err)
	}
	if got := SecretsToAsk(spec, args); len(got) != 0 {
		t.Fatalf("asked for %+v with --at-sign-in", got)
	}
	if _, err := spec.Validate(args); err != nil {
		t.Fatalf("validate with --at-sign-in: %v", err)
	}
	// Asked for explicitly, it's still asked for.
	args["password"] = AskSecret
	if got := SecretsToAsk(spec, args); len(got) != 1 {
		t.Fatalf("want the password asked for, got %+v", got)
	}

	args, _ = ParseArgs(spec, []string{"ada"})
	if got := SecretsToAsk(spec, args); len(got) != 1 || got[0].Name != "password" {
		t.Fatalf("want the password asked for, got %+v", got)
	}
	if _, err := spec.Validate(args); err == nil {
		t.Fatal("validated without the password or --at-sign-in")
	}
}

func TestReadFiles(t *testing.T) {
	spec := registry.Spec{Name: "crash-dumps on", Args: []registry.Arg{
		{Name: "public-key", Kind: registry.File, Required: true, Positional: true},
	}}
	dir := t.TempDir()
	pub := filepath.Join(dir, "key.pub")
	os.WriteFile(pub, []byte("-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n"), 0o644)
	args := map[string]string{"public-key": pub}
	if err := ReadFiles(spec, args, strings.NewReader("")); err != nil || !strings.HasPrefix(args["public-key"], "-----BEGIN PUBLIC KEY") {
		t.Fatalf("%v: %q", err, args["public-key"])
	}

	// - is standard input.
	args = map[string]string{"public-key": "-"}
	if err := ReadFiles(spec, args, strings.NewReader("ssh-ed25519 AAAA me")); err != nil || args["public-key"] != "ssh-ed25519 AAAA me" {
		t.Fatalf("%v: %q", err, args["public-key"])
	}

	// A private key is never sent.
	for _, text := range []string{
		"-----BEGIN OPENSSH PRIVATE KEY-----\nb3Blbg==\n-----END OPENSSH PRIVATE KEY-----\n",
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE\n-----END RSA PRIVATE KEY-----\n",
		"PuTTY-User-Key-File-3: ssh-ed25519\n",
	} {
		priv := filepath.Join(dir, "key")
		os.WriteFile(priv, []byte(text), 0o600)
		args = map[string]string{"public-key": priv}
		err := ReadFiles(spec, args, strings.NewReader(""))
		if err == nil || !strings.Contains(err.Error(), "private key") || args["public-key"] != priv {
			t.Errorf("%q: %v, %q", text[:20], err, args["public-key"])
		}
	}

	// A missing file says so.
	args = map[string]string{"public-key": filepath.Join(dir, "nope")}
	if err := ReadFiles(spec, args, strings.NewReader("")); err == nil || !strings.Contains(err.Error(), "can't read") {
		t.Fatalf("missing file: %v", err)
	}
}
