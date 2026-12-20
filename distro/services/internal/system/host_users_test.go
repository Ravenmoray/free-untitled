package system

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// These tests run Host against account files in a temporary folder, with
// a stand-in pw(8) that records how it was called.

const (
	testPasswd = `# comment
root:*:0:0:Charlie &:/root:/bin/sh
nobody:*:65534:65534:Unprivileged user:/nonexistent:/usr/sbin/nologin
ada:*:1001:1001:Ada Lovelace,,,:/home/ada:/bin/sh
`
	testMaster = `root:*:0:0::0:0:Charlie &:/root:/bin/sh
nobody:*:65534:65534::0:0:Unprivileged user:/nonexistent:/usr/sbin/nologin
ada:$6$salt$hash:1001:1001::0:0:Ada Lovelace,,,:/home/ada:/bin/sh
`
	testGroup = `wheel:*:0:root,ada
ada:*:1001:
`
)

type testHost struct {
	*Host
	dir string
	log string // what the stand-in pw was asked to do
}

func newTestHost(t *testing.T) testHost {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	dir := t.TempDir()
	h := &Host{
		Etc:      filepath.Join(dir, "etc"),
		HomeRoot: filepath.Join(dir, "home"),
		CronTabs: filepath.Join(dir, "var/cron/tabs"),
		MailDir:  filepath.Join(dir, "var/mail"),
		Stash:    filepath.Join(dir, "var/db/utd/accounts"),
	}
	for _, d := range []string{h.Etc, h.HomeRoot, h.CronTabs, h.MailDir, filepath.Join(dir, "bin")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, s string) {
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(h.Etc, "passwd"), testPasswd)
	write(filepath.Join(h.Etc, "master.passwd"), testMaster)
	write(filepath.Join(h.Etc, "group"), testGroup)
	write(filepath.Join(h.Etc, "shells"), "# shells\n/bin/sh\n/bin/csh\n")

	// The stand-in pw logs its arguments, and what it read on standard
	// input on a line starting with "stdin:".
	log := filepath.Join(dir, "pw.log")
	pw := `#!/bin/sh
echo "$*" >> "` + log + `"
if [ -e "` + filepath.Join(dir, "pw.fail") + `" ]; then echo "pw: it failed" >&2; exit 1; fi
case "$*" in
usernext*) echo 1002:1002 ;;
*" -h 0"|*" -H 0") read -r line; echo "stdin:$line" >> "` + log + `" ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "bin", "pw"), []byte(pw), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	return testHost{Host: h, dir: dir, log: log}
}

func (th testHost) calls(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(th.log)
	os.Remove(th.log)
	return string(b)
}

func TestHostReadsAccounts(t *testing.T) {
	h := newTestHost(t)
	users, err := h.Users()
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 3 || users[0].FullName != "Charlie Root" || users[2].FullName != "Ada Lovelace" {
		t.Fatalf("got %+v", users)
	}
	if users[0].Person() || users[1].Person() || !users[2].Person() {
		t.Fatal("only ada is a person")
	}
	if m, _ := h.GroupMembers("wheel"); strings.Join(m, ",") != "root,ada" {
		t.Fatalf("wheel: %q", m)
	}
	if g, _ := h.MemberOf("ada"); strings.Join(g, ",") != "wheel" {
		t.Fatalf("ada's groups: %q", g)
	}
	for name, want := range map[string]string{"root": "locked", "ada": Fingerprint("$6$salt$hash"), "nobody": "locked", "zed": ""} {
		if got, _ := h.Password(name); got != want {
			t.Errorf("Password(%s) = %q, want %q", name, got, want)
		}
	}
	if uid, gid, _ := h.NextIDs(); uid != 1002 || gid != 1002 {
		t.Fatalf("next IDs %d:%d", uid, gid)
	}
}

func TestHostPasswordsGoThroughStdin(t *testing.T) {
	h := newTestHost(t)
	if err := h.SetPassword("ada", "s3cret pass", ""); err != nil {
		t.Fatal(err)
	}
	got := h.calls(t)
	want := "usermod -n ada -h 0\nstdin:s3cret pass\n"
	if got != want {
		t.Fatalf("pw calls:\n%s\nwant:\n%s", got, want)
	}
	if err := h.SetPassword("ada", "two\nlines", ""); err == nil {
		t.Fatal("a password with a line break must be refused")
	}

	// Locking keeps the old hash where only root can read it, and
	// restoring puts exactly that hash back.
	if err := h.LockPassword("ada"); err != nil {
		t.Fatal(err)
	}
	fp := Fingerprint("$6$salt$hash")
	kept := filepath.Join(h.Stash, "passwords", strings.TrimPrefix(fp, "fp:"))
	if st, err := os.Stat(kept); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("kept hash: %v %v", st, err)
	}
	if got := h.calls(t); got != "usermod -n ada -H 0\nstdin:*\n" {
		t.Fatalf("lock calls: %q", got)
	}
	if err := h.RestorePassword("ada", fp); err != nil {
		t.Fatal(err)
	}
	if got := h.calls(t); got != "usermod -n ada -H 0\nstdin:$6$salt$hash\n" {
		t.Fatalf("restore calls: %q", got)
	}
	if _, err := os.Stat(kept); !os.IsNotExist(err) {
		t.Fatal("the kept hash should be removed once restored")
	}
	if err := h.RestorePassword("ada", fp); err == nil {
		t.Fatal("restoring a password that wasn't kept must fail")
	}
}

func TestHostRemoveUserSetsFilesAside(t *testing.T) {
	h := newTestHost(t)
	crontab := filepath.Join(h.CronTabs, "ada")
	mail := filepath.Join(h.MailDir, "ada")
	os.WriteFile(crontab, []byte("@daily backup\n"), 0o600)
	os.WriteFile(mail, []byte("From: root\n"), 0o600)

	if err := h.RemoveUser("ada"); err != nil {
		t.Fatal(err)
	}
	if got := h.calls(t); got != "userdel -n ada\n" {
		t.Fatalf("pw calls: %q (the home folder must not be removed with -r)", got)
	}
	for _, p := range []string{crontab, mail} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s should have been set aside", p)
		}
	}

	// pw useradd leaves an empty mailbox; restoring replaces it.
	os.WriteFile(mail, nil, 0o600)
	os.MkdirAll(filepath.Join(h.HomeRoot, "ada"), 0o755)
	u := User{Name: "ada", UID: 1001, GID: 1001, FullName: "Ada Lovelace", Home: filepath.Join(h.HomeRoot, "ada"), Shell: "/bin/sh"}
	if err := h.AddUser(u); err != nil {
		t.Fatal(err)
	}
	calls := h.calls(t)
	if strings.Contains(calls, "groupadd") || strings.Contains(calls, " -m") {
		t.Fatalf("group 1001 exists and so does the home folder, so neither should be made:\n%s", calls)
	}
	if !strings.Contains(calls, "useradd -n ada -u 1001 -g 1001 -c Ada Lovelace -d "+u.Home+" -s /bin/sh -w no") {
		t.Fatalf("useradd call: %s", calls)
	}
	for p, want := range map[string]string{crontab: "@daily backup\n", mail: "From: root\n"} {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s = %q, want %q", p, b, want)
		}
	}
	if _, err := os.Stat(h.setAsideDir("ada", 1001)); !os.IsNotExist(err) {
		t.Fatal("the set-aside folder should be gone")
	}
}

func TestHostAddUserMakesGroupAndHome(t *testing.T) {
	h := newTestHost(t)
	u := User{Name: "bob", UID: 1002, GID: 1002, FullName: "Bob", Home: filepath.Join(h.HomeRoot, "bob"), Shell: "/bin/sh"}
	if err := h.AddUser(u); err != nil {
		t.Fatal(err)
	}
	want := "groupadd -n bob -g 1002\nuseradd -n bob -u 1002 -g 1002 -c Bob -d " + u.Home + " -s /bin/sh -w no -m\n"
	if got := h.calls(t); got != want {
		t.Fatalf("pw calls:\n%s\nwant:\n%s", got, want)
	}
}

func TestHostRemoveHomeIsCareful(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to give folders owners")
	}
	h := newTestHost(t)
	mk := func(name string, uid int) string {
		p := filepath.Join(h.HomeRoot, name)
		if err := os.MkdirAll(filepath.Join(p, "Documents"), 0o755); err != nil {
			t.Fatal(err)
		}
		os.Chown(p, uid, uid)
		return p
	}
	ada := mk("ada", 1001)    // ada still has an account
	sys := mk("daemon", 1)    // a system account's
	gone := mk("ghost", 1500) // nobody's any more
	outside := filepath.Join(h.dir, "elsewhere")
	os.MkdirAll(outside, 0o755)
	os.Chown(outside, 1500, 1500)
	link := filepath.Join(h.HomeRoot, "link")
	os.Symlink(outside, link)

	for path, why := range map[string]string{
		h.HomeRoot:                       "isn't in",
		ada:                              "belongs to ada",
		sys:                              "system account",
		outside:                          "isn't in",
		link:                             "isn't a folder",
		gone + "/..":                     "clean",
		filepath.Join(gone, "Documents"): "isn't in",
	} {
		err := h.RemoveHome(path)
		if err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("RemoveHome(%s): got %v, want an error with %q", path, err, why)
		}
	}
	for _, p := range []string{ada, sys, outside, gone} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("%s should still exist", p)
		}
	}
	if err := h.RemoveHome(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatal("the orphaned home folder should be gone")
	}
}

// The empty mailbox pw useradd makes holds nothing, so it isn't kept.
func TestHostRemoveUserSkipsEmptyMailbox(t *testing.T) {
	h := newTestHost(t)
	os.WriteFile(filepath.Join(h.MailDir, "ada"), nil, 0o600)
	if err := h.RemoveUser("ada"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.setAsideDir("ada", 1001)); !os.IsNotExist(err) {
		t.Fatal("nothing should have been set aside")
	}
}
