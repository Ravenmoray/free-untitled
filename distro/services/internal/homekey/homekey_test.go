package homekey

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Few rounds, so the tests are quick.
const testIterations = 1000

func newFile(t *testing.T) (*File, []byte, string) {
	t.Helper()
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	rk, pub, err := NewRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	f, err := New("ada", key, "ada's password", testIterations, pub)
	if err != nil {
		t.Fatal(err)
	}
	return f, key, rk
}

func TestPasswordAndRecoveryKeyOpenIt(t *testing.T) {
	f, key, rk := newFile(t)
	got, err := f.Unlock("ada's password")
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unlock: %x, %v", got, err)
	}
	if _, err := f.Unlock("not ada's password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	got, err = f.Recover(rk)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("recover: %x, %v", got, err)
	}
	other, _, _ := NewRecoveryKey()
	if _, err := f.Recover(other); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("someone else's recovery key: %v", err)
	}
}

func TestANewPasswordKeepsTheRecoveryKey(t *testing.T) {
	f, key, rk := newFile(t)
	if err := f.SetPassword(key, "new password", testIterations); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Unlock("ada's password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("old password still opens it: %v", err)
	}
	if got, err := f.Unlock("new password"); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("new password: %v", err)
	}
	if got, err := f.Recover(rk); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("recovery key after a new password: %v", err)
	}

	// A new recovery key replaces the old one.
	rk2, pub2, _ := NewRecoveryKey()
	if err := f.SetRecovery(key, pub2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Recover(rk); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("old recovery key still opens it: %v", err)
	}
	if got, err := f.Recover(rk2); err != nil || !bytes.Equal(got, key) {
		t.Fatalf("new recovery key: %v", err)
	}
}

func TestLocksAreBoundToTheAccount(t *testing.T) {
	f, _, rk := newFile(t)
	f.User = "grace"
	if _, err := f.Unlock("ada's password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("password lock moved to another account: %v", err)
	}
	if _, err := f.Recover(rk); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("recovery lock moved to another account: %v", err)
	}
}

func TestTamperingIsNoticed(t *testing.T) {
	f, _, rk := newFile(t)
	f.Password.Key[0] ^= 1
	f.Recovery.Key[0] ^= 1
	if _, err := f.Unlock("ada's password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("tampered password lock: %v", err)
	}
	if _, err := f.Recover(rk); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("tampered recovery lock: %v", err)
	}
	f.Recovery = nil
	if _, err := f.Recover(rk); !errors.Is(err, ErrNoRecoveryKey) {
		t.Fatalf("no recovery lock: %v", err)
	}
}

func TestRecoveryKeysAreTypedLoosely(t *testing.T) {
	rk, pub, err := NewRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^([0-9A-HJKMNP-TV-Z]{4}-){5}[0-9A-HJKMNP-TV-Z]{4}$`).MatchString(rk) {
		t.Fatalf("recovery key %q", rk)
	}
	loose := strings.ToLower(strings.ReplaceAll(rk, "-", " "))
	loose = strings.NewReplacer("0", "o", "1", "l").Replace(loose)
	got, err := RecoveryPublic(loose)
	if err != nil || !bytes.Equal(got, pub) {
		t.Fatalf("%q: %v", loose, err)
	}
	for _, bad := range []string{"", rk[:len(rk)-1], rk + "7", strings.Replace(rk, rk[:1], "U", 1)} {
		var fe *FormatError
		if _, err := RecoveryPublic(bad); !errors.As(err, &fe) {
			t.Errorf("%q: want a format error, got %v", bad, err)
		}
	}
	// Each is new.
	rk2, _, _ := NewRecoveryKey()
	if rk2 == rk {
		t.Fatal("the same recovery key twice")
	}
}

func TestKeyFilesAreRootOnly(t *testing.T) {
	f, key, _ := newFile(t)
	path := filepath.Join(t.TempDir(), "keys", "ada")
	if err := Write(path, f); err != nil {
		t.Fatal(err)
	}
	for p, mode := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700 | os.ModeDir} {
		if st, err := os.Stat(p); err != nil || st.Mode() != mode {
			t.Errorf("%s: %v, %v", p, st.Mode(), err)
		}
	}
	got, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if k, err := got.Unlock("ada's password"); err != nil || !bytes.Equal(k, key) {
		t.Fatalf("read back: %v", err)
	}
	if _, err := os.Stat(path + ".new"); !os.IsNotExist(err) {
		t.Fatalf("left %s.new: %v", path, err)
	}
	if b, _ := os.ReadFile(path); bytes.Contains(b, []byte(Passphrase(key))) {
		t.Fatal("the key file holds the folder key")
	}
}

// The real number of rounds takes a moment, not too long, on a computer
// from the last few years.
func TestDefaultIterationsTakeAMoment(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	key, _ := NewKey()
	_, pub, _ := NewRecoveryKey()
	start := time.Now()
	f, err := New("ada", key, "ada's password", DefaultIterations, pub)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Unlock("ada's password"); err != nil {
		t.Fatal(err)
	}
	t.Logf("locking and unlocking with %d rounds took %v", DefaultIterations, time.Since(start))
}

func TestRecoveryKeyEndsWith(t *testing.T) {
	const key = "7KQ2-M9XD-0A1B-C2D3-E4F5-G6H7"
	for typed, want := range map[string]bool{
		"E4F5-G6H7": true, "e4f5g6h7": true, "E4F5 G6H7": true, " e4f5-g6h7 ": true,
		"G6H7": false, "C2D3-E4F5": false, "": false, "E4F5-G6H8": false,
	} {
		if got := RecoveryKeyEndsWith(key, typed, 2); got != want {
			t.Errorf("%q: %v, want %v", typed, got, want)
		}
	}
	// O for 0 and I or L for 1, as when recovering.
	if !RecoveryKeyEndsWith(key, "oaib-c2d3-e4f5-g6h7", 4) || !RecoveryKeyEndsWith(key, "0ALB C2D3 E4F5 G6H7", 4) {
		t.Error("O, I and L aren't read as 0 and 1")
	}
}

func TestCheckingTheRecoveryKey(t *testing.T) {
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	rk, pub, err := NewRecoveryKey()
	if err != nil {
		t.Fatal(err)
	}
	f := &File{Version: 1, User: "ada"}
	if err := f.SetRecovery(key, pub); err != nil {
		t.Fatal(err)
	}
	made := f.Recovery.Made
	if made.IsZero() || !f.Recovery.Checked.IsZero() {
		t.Fatalf("a new key: made %v, checked %v", made, f.Recovery.Checked)
	}
	// Unchecked: due a day after it was made.
	if f.Recovery.CheckDue(made.Add(time.Hour)) || !f.Recovery.CheckDue(made.Add(25*time.Hour)) {
		t.Fatal("an unchecked key isn't due a day after it was made")
	}
	other, _, _ := NewRecoveryKey()
	if err := f.CheckRecovery(other, made); !errors.Is(err, ErrWrongRecoveryKey) {
		t.Fatalf("another key: %v", err)
	}
	if !f.Recovery.Checked.IsZero() {
		t.Fatal("a wrong key counted as a check")
	}
	at := made.Add(48 * time.Hour)
	if err := f.CheckRecovery(strings.ToLower(rk), at); err != nil {
		t.Fatal(err)
	}
	if !f.Recovery.Checked.Equal(at) {
		t.Fatalf("checked %v, want %v", f.Recovery.Checked, at)
	}
	// Checked: due again after half a year.
	if f.Recovery.CheckDue(at.Add(100*24*time.Hour)) || !f.Recovery.CheckDue(at.Add(200*24*time.Hour)) {
		t.Fatal("a checked key isn't due again after half a year")
	}
	// A new recovery key starts unchecked.
	if err := f.SetRecovery(key, pub); err != nil {
		t.Fatal(err)
	}
	if !f.Recovery.Checked.IsZero() {
		t.Fatal("a new recovery key kept the old one's check")
	}
	// A key file from before these were kept is due at once.
	old := &RecoveryLock{}
	if !old.CheckDue(time.Now()) {
		t.Fatal("a key without a date isn't due")
	}
}
