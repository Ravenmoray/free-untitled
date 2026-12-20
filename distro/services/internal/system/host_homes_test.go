package system

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
)

// newKeyTestHost is a test host where ada's home folder is an encrypted
// file system, zroot/home/ada, as a stand-in zfs(8) tells it, whose key
// is in ada's key file, locked with "old password".
func newKeyTestHost(t *testing.T) (th testHost, u User, key []byte, recoveryKey string) {
	t.Helper()
	old := keyIterations
	keyIterations = 1000
	t.Cleanup(func() { keyIterations = old })

	th = newTestHost(t)
	th.HomeKeys = filepath.Join(th.HomeRoot, ".keys")
	root, err := filepath.EvalSymlinks(th.HomeRoot)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"passwd", "master.passwd"} {
		path := filepath.Join(th.Etc, f)
		b, _ := os.ReadFile(path)
		b = []byte(strings.ReplaceAll(string(b), ":/home/ada:", ":"+th.HomeRoot+"/ada:"))
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	key, _ = homekey.NewKey()
	recoveryKey, pub, _ := homekey.NewRecoveryKey()
	f, err := homekey.New("ada", key, "old password", keyIterations, pub)
	if err != nil {
		t.Fatal(err)
	}
	if err := homekey.Write(filepath.Join(th.HomeKeys, "ada"), f); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(th.dir, "zfs")
	os.MkdirAll(state, 0o755)
	os.WriteFile(filepath.Join(state, "passphrase"), []byte(homekey.Passphrase(key)+"\n"), 0o600)
	os.WriteFile(filepath.Join(state, "keystatus"), []byte("unavailable\n"), 0o600)
	zfs := `#!/bin/sh
S="` + state + `"
echo "$*" >> "$S/log"
case "$*" in
"list -H -o name,mountpoint ` + root + `") printf 'zroot/home\t%s\n' "` + root + `" ;;
"list -H -o name -d 1 zroot/home") printf 'zroot/home\nzroot/home/ada\n' ;;
"get -H -p -o property,value "*" zroot/home/ada")
	printf 'encryption\taes-256-gcm\nkeyformat\tpassphrase\nencryptionroot\tzroot/home/ada\n'
	printf 'keystatus\t%s\nmounted\tno\nmountpoint\t%s\n' "$(cat "$S/keystatus")" "` + root + `/ada" ;;
"list -H -t snapshot -d 1 -o name zroot/home/ada") ;;
"load-key zroot/home/ada")
	read -r line
	if [ "$line" != "$(cat "$S/passphrase")" ]; then echo "Key load error: Incorrect key provided for 'zroot/home/ada'." >&2; exit 1; fi
	echo available > "$S/keystatus" ;;
"mount zroot/home/ada") ;;
*) echo "the stand-in zfs doesn't know: zfs $*" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(th.dir, "bin", "zfs"), []byte(zfs), 0o755); err != nil {
		t.Fatal(err)
	}
	u, ok, err := th.user("ada")
	if err != nil || !ok {
		t.Fatalf("ada: %v %v", ok, err)
	}
	return th, u, key, recoveryKey
}

func readKey(t *testing.T, th testHost) *homekey.File {
	t.Helper()
	f, err := homekey.Read(filepath.Join(th.HomeKeys, "ada"))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestHostHomeKeyState(t *testing.T) {
	th, u, _, _ := newKeyTestHost(t)
	st, err := th.HomeState(u)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Encrypted || st.Unlocked || !st.RecoveryKey || st.Problem != "" {
		t.Fatalf("state: %+v", st)
	}
	os.Remove(filepath.Join(th.HomeKeys, "ada"))
	st, _ = th.HomeState(u)
	if !strings.Contains(st.Problem, "is missing, so it can't be unlocked") || st.RecoveryKey {
		t.Fatalf("without a key file: %+v", st)
	}
	// Another account's key file doesn't open it.
	_, pub, _ := homekey.NewRecoveryKey()
	f, err := homekey.New("grace", make([]byte, homekey.KeySize), "x", 1, pub)
	if err != nil {
		t.Fatal(err)
	}
	homekey.Write(filepath.Join(th.HomeKeys, "ada"), f)
	if st, _ = th.HomeState(u); !strings.Contains(st.Problem, "grace's, not ada's") {
		t.Fatalf("with grace's key file: %+v", st)
	}
}

func TestHostUnlocksWithTheKeyFile(t *testing.T) {
	th, u, _, _ := newKeyTestHost(t)
	var wp *WrongPasswordError
	if err := th.UnlockHome(u, "not it"); !errors.As(err, &wp) {
		t.Fatalf("wrong password: %v", err)
	}
	if err := th.UnlockHome(u, "old password"); err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(th.dir, "zfs", "log"))
	if !strings.Contains(string(log), "load-key zroot/home/ada\n") || !strings.Contains(string(log), "mount zroot/home/ada\n") {
		t.Fatalf("zfs calls:\n%s", log)
	}
	if strings.Contains(string(log), "old password") {
		t.Fatal("the password reached zfs's arguments")
	}
}

func TestHostPasswordRelocksTheHomeKey(t *testing.T) {
	th, _, key, rk := newKeyTestHost(t)
	th.calls(t)
	if err := th.SetPassword("ada", "new password", ""); !errors.Is(err, ErrCurrentPasswordNeeded) {
		t.Fatalf("without the current password: %v", err)
	}
	var wp *WrongPasswordError
	if err := th.SetPassword("ada", "new password", "not it"); !errors.As(err, &wp) {
		t.Fatalf("a wrong current password: %v", err)
	}
	if calls := th.calls(t); calls != "" {
		t.Fatalf("pw ran: %s", calls)
	}

	// If pw fails, the key file goes back as it was.
	os.WriteFile(filepath.Join(th.dir, "pw.fail"), nil, 0o600)
	if err := th.SetPassword("ada", "new password", "old password"); err == nil {
		t.Fatal("pw failed, but SetPassword didn't")
	}
	if _, err := readKey(t, th).Unlock("old password"); err != nil {
		t.Fatalf("after pw failed, the old password doesn't open the key: %v", err)
	}
	os.Remove(filepath.Join(th.dir, "pw.fail"))
	th.calls(t)

	if err := th.SetPassword("ada", "new password", "old password"); err != nil {
		t.Fatal(err)
	}
	if got := th.calls(t); got != "usermod -n ada -h 0\nstdin:new password\n" {
		t.Fatalf("pw calls: %q", got)
	}
	f := readKey(t, th)
	if _, err := f.Unlock("old password"); err == nil {
		t.Fatal("the old password still opens the key")
	}
	if k, err := f.Unlock("new password"); err != nil || string(k) != string(key) {
		t.Fatalf("the new password: %v", err)
	}
	if k, err := f.Recover(rk); err != nil || string(k) != string(key) {
		t.Fatalf("the recovery key after a new password: %v", err)
	}
}

func TestHostRecoversAndReplacesTheRecoveryKey(t *testing.T) {
	th, u, key, rk := newKeyTestHost(t)
	if err := th.RecoverHome(u, strings.Replace(rk, rk[:1], "U", 1), "third password"); err == nil {
		t.Fatal("recovered with a mistyped recovery key")
	}
	other, _, _ := homekey.NewRecoveryKey()
	if err := th.RecoverHome(u, other, "third password"); !errors.Is(err, homekey.ErrWrongRecoveryKey) {
		t.Fatalf("another recovery key: %v", err)
	}
	th.calls(t)
	if err := th.RecoverHome(u, strings.ToLower(rk), "third password"); err != nil {
		t.Fatal(err)
	}
	if got := th.calls(t); got != "usermod -n ada -h 0\nstdin:third password\n" {
		t.Fatalf("pw calls: %q", got)
	}
	if k, err := readKey(t, th).Unlock("third password"); err != nil || string(k) != string(key) {
		t.Fatalf("after recovering: %v", err)
	}

	rk2, pub2, _ := homekey.NewRecoveryKey()
	var wp *WrongPasswordError
	if err := th.NewRecoveryKey(u, "old password", pub2); !errors.As(err, &wp) {
		t.Fatalf("a new recovery key with the old password: %v", err)
	}
	if err := th.NewRecoveryKey(u, "third password", pub2); err != nil {
		t.Fatal(err)
	}
	f := readKey(t, th)
	if _, err := f.Recover(rk); !errors.Is(err, homekey.ErrWrongRecoveryKey) {
		t.Fatalf("the old recovery key: %v", err)
	}
	if k, err := f.Recover(rk2); err != nil || string(k) != string(key) {
		t.Fatalf("the new recovery key: %v", err)
	}
	if k, err := f.Unlock("third password"); err != nil || string(k) != string(key) {
		t.Fatalf("the password after a new recovery key: %v", err)
	}
}
