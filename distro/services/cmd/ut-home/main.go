// Command ut-home opens, re-locks and encrypts people's home folders for
// pam_ut_home(8), which runs it as root with the account name in
// PAM_USER and secrets on standard input.  Its first argument says what
// to do:
//
//	key      open the home folder's key with the password and print it, in
//	         hexadecimal, for pam_zfs_key to unlock the home folder with
//	rekey    lock the key with a new password: standard input is the
//	         current password, a NUL, and the new one
//	sign-in  encrypt the home folder, if its owner asked for that to happen
//	         as they next sign in at the computer
//	checked  record that the recovery key on standard input, just shown at
//	         sign-in, had its end typed back right
//	check-in remind the person signing in to check their recovery key, if
//	         it's time to
//	mount    unlock the home folder with its key, as key prints it, when
//	         that was opened in another process than the session's, as
//	         sshd's keyboard-interactive authentication does
//
// key and rekey read the key file in UT_HOME_KEYS (/home/.keys) and need
// nothing else, so signing in works even while the system services
// don't.  They exit 1 when the password doesn't open the key.  So does
// mount, which loads the key and mounts the home folder itself.
//
// sign-in, checked and check-in ask the system services; what sign-in and
// check-in print is shown to the person signing in.  Nothing there is a
// reason to refuse a sign-in, so they exit 0, or sign-in 10 once it has
// shown them a recovery key, for pam_ut_home to wait until they have
// written it down.
package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/syslog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/cli"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/system"
)

// Exit statuses, as pam_ut_home reads them.
const (
	exitOK        = 0
	exitWrong     = 1  // the password doesn't open the key
	exitFailed    = 3  // something else went wrong
	exitShownKey  = 10 // sign-in showed a recovery key
	defaultKeyDir = "/home/.keys"
)

func main() {
	logf := func(format string, a ...any) {}
	// At info, so it goes to auth.log and not the console being signed
	// in at.
	if w, err := syslog.New(syslog.LOG_AUTH|syslog.LOG_INFO, "ut-home"); err == nil {
		defer w.Close()
		logf = func(format string, a ...any) { w.Info(fmt.Sprintf(format, a...)) }
	}
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	// pam_ut_home gives it no PATH, and mount runs zfs(8).  It runs as
	// root, so it uses the system's own programs only.
	os.Setenv("PATH", "/sbin:/bin:/usr/sbin:/usr/bin")
	in, _ := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
	defer clear(in)
	name := os.Getenv("PAM_USER")
	keys := os.Getenv("UT_HOME_KEYS")
	if keys == "" {
		keys = defaultKeyDir
	}
	switch os.Args[1] {
	case "key":
		os.Exit(openKey(keys, name, string(in), os.Stdout, logf))
	case "rekey":
		old, new, ok := bytes.Cut(in, []byte{0})
		if !ok {
			logf("rekey for %s: no new password was given", name)
			os.Exit(exitFailed)
		}
		os.Exit(rekey(keys, name, string(old), string(new), logf))
	case "mount":
		h := system.NewHost()
		h.HomeKeys = keys
		os.Exit(mount(h, name, string(bytes.TrimSpace(in)), logf))
	case "sign-in", "checked", "check-in":
		socket := os.Getenv("UT_SOCKET")
		if socket == "" {
			socket = protocol.DefaultSocket
		}
		c, err := cli.Dial(socket)
		if err != nil {
			logf("can't reach the system services: %v", err)
			return
		}
		status := exitOK
		switch os.Args[1] {
		case "sign-in":
			if signIn(c, name, string(in), os.Stdout, logf) {
				status = exitShownKey
			}
		case "checked":
			status = recordChecked(c, name, string(bytes.TrimSpace(in)), logf)
		case "check-in":
			checkIn(c, name, time.Now(), os.Stdout, logf)
		}
		c.Close()
		os.Exit(status)
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
}

const usage = "usage: ut-home key|rekey|sign-in|checked|check-in|mount"

// unlocker unlocks a home folder with its key.
type unlocker interface {
	Users() ([]system.User, error)
	UnlockHomeWithKey(u system.User, key []byte) error
}

// mount unlocks name's home folder with its key, in hexadecimal.
func mount(h unlocker, name, passphrase string, logf func(string, ...any)) int {
	key, err := hex.DecodeString(passphrase)
	defer clear(key)
	if err != nil || len(key) != homekey.KeySize {
		logf("can't unlock %s's home folder: that isn't a home folder key", name)
		return exitFailed
	}
	users, err := h.Users()
	if err != nil {
		logf("can't unlock %s's home folder: %v", name, err)
		return exitFailed
	}
	for _, u := range users {
		if u.Name != name {
			continue
		}
		if err := h.UnlockHomeWithKey(u, key); err != nil {
			logf("can't unlock %s's home folder: %v", name, err)
			return exitFailed
		}
		logf("unlocked %s's home folder", name)
		return exitOK
	}
	logf("can't unlock %s's home folder: there's no such account", name)
	return exitFailed
}

// recordChecked records that name typed back the end of the recovery key
// just shown to them right.
func recordChecked(c caller, name, recoveryKey string, logf func(string, ...any)) int {
	resp, err := c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption check-recovery-key",
		Args: map[string]string{"name": name, "recovery-key": recoveryKey}})
	if err != nil || !resp.OK {
		logf("can't record that %s checked their recovery key: %s", name, describe(resp, err))
		return exitFailed
	}
	logf("%s checked their recovery key", name)
	return exitOK
}

// checkIn reminds name to check their recovery key, if it's time to: a
// key that wasn't checked when it was shown, a day after; one that was,
// every half year.
func checkIn(c caller, name string, now time.Time, out io.Writer, logf func(string, ...any)) {
	resp, err := c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption status"})
	if err != nil || !resp.OK {
		logf("can't read the encryption status: %v", describe(resp, err))
		return
	}
	var status struct {
		Homes []struct {
			User    string    `json:"user"`
			Checked time.Time `json:"recovery_key_checked"`
			Due     bool      `json:"recovery_key_check_due"`
		} `json:"homes"`
	}
	if err := json.Unmarshal(resp.Data, &status); err != nil {
		logf("can't read the encryption status: %v", err)
		return
	}
	for _, h := range status.Homes {
		if h.User != name || !h.Due {
			continue
		}
		if h.Checked.IsZero() {
			fmt.Fprintln(out, "Your recovery key hasn't been checked, so it may not have been written down right.")
		} else {
			fmt.Fprintf(out, "Your recovery key was last checked on %s.\n", h.Checked.In(now.Location()).Format("2 January 2006"))
		}
		fmt.Fprintf(out, "If you have it, check it with: %s encryption check-recovery-key %s\n", core.CLIName, name)
		fmt.Fprintf(out, "If you can't find it, make a new one: %s encryption new-recovery-key %s\n", core.CLIName, name)
	}
}

// readKeyFile reads an account's key file.
func readKeyFile(dir, name string) (*homekey.File, string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return nil, "", fmt.Errorf("%q isn't an account name", name)
	}
	path := filepath.Join(dir, name)
	f, err := homekey.Read(path)
	if err == nil && f.User != name {
		err = fmt.Errorf("%s is %s's key file", path, f.User)
	}
	return f, path, err
}

// openKey prints the key a home folder opens with, if the password opens
// it.
func openKey(dir, name, password string, out io.Writer, logf func(string, ...any)) int {
	f, _, err := readKeyFile(dir, name)
	if err != nil {
		logf("can't open %s's home folder key: %v", name, err)
		return exitFailed
	}
	key, err := f.Unlock(password)
	if errors.Is(err, homekey.ErrWrongPassword) {
		return exitWrong
	} else if err != nil {
		logf("can't open %s's home folder key: %v", name, err)
		return exitFailed
	}
	defer clear(key)
	fmt.Fprintln(out, homekey.Passphrase(key))
	return exitOK
}

// rekey locks a home folder's key with a new password.
func rekey(dir, name, old, new string, logf func(string, ...any)) int {
	f, path, err := readKeyFile(dir, name)
	if err != nil {
		logf("can't lock %s's home folder key with the new password: %v", name, err)
		return exitFailed
	}
	key, err := f.Unlock(old)
	if errors.Is(err, homekey.ErrWrongPassword) {
		return exitWrong
	} else if err != nil {
		logf("can't lock %s's home folder key with the new password: %v", name, err)
		return exitFailed
	}
	defer clear(key)
	if err := f.SetPassword(key, new, homekey.DefaultIterations); err == nil {
		err = homekey.Write(path, f)
	}
	if err != nil {
		logf("can't lock %s's home folder key with the new password: %v", name, err)
		return exitFailed
	}
	logf("locked %s's home folder key with their new password", name)
	return exitOK
}

// caller sends a request to the system services.
type caller interface {
	Do(protocol.Request) (protocol.Response, error)
}

// signIn encrypts name's home folder if that's waiting to be done, and
// says whether it showed a recovery key.  The password is only sent when
// it is.
func signIn(c caller, name, password string, out io.Writer, logf func(string, ...any)) (shownKey bool) {
	resp, err := c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption status"})
	if err != nil || !resp.OK {
		logf("can't read the encryption status: %v", describe(resp, err))
		return false
	}
	var status struct {
		Homes []struct {
			User     string `json:"user"`
			AtSignIn bool   `json:"encrypt_at_sign_in"`
		} `json:"homes"`
	}
	if err := json.Unmarshal(resp.Data, &status); err != nil {
		logf("can't read the encryption status: %v", err)
		return false
	}
	waiting := false
	for _, h := range status.Homes {
		waiting = waiting || (h.User == name && h.AtSignIn)
	}
	if !waiting {
		return false
	}

	encrypt := func(dryRun bool) (protocol.Response, error) {
		return c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption sign-in",
			Args: map[string]string{"name": name, "password": password}, DryRun: dryRun})
	}
	// Find out first whether it can be done now, so as not to say it's
	// starting when it isn't.
	if resp, err = encrypt(true); err == nil && resp.OK {
		fmt.Fprintln(out, "Encrypting your home folder. If it's big this takes a while; don't turn off the computer.")
		resp, err = encrypt(false)
	}
	switch {
	case err == nil && resp.OK && resp.Change != nil:
		fmt.Fprintln(out, "Your home folder is encrypted. It unlocks when you sign in with your password, and locks when you sign out.")
		logf("encrypted %s's home folder", name)
		var data struct {
			RecoveryKey string `json:"recovery_key"`
		}
		if json.Unmarshal(resp.Data, &data) == nil && data.RecoveryKey != "" {
			fmt.Fprintln(out, "")
			fmt.Fprintln(out, "Your recovery key: "+data.RecoveryKey)
			fmt.Fprintln(out, "")
			fmt.Fprintln(out, "Write it down and keep it somewhere safe, away from the computer. If you forget your password, it opens your home folder. It isn't shown again.")
			return true
		}
	case err == nil && resp.OK:
		// Nothing to do after all.
	case err == nil && resp.Error.Code == protocol.ErrUsage:
		// Written for the person signing in, with what to do.
		fmt.Fprintln(out, resp.Error.Message)
		if resp.Error.Fix != "" {
			fmt.Fprintln(out, resp.Error.Fix)
		}
		logf("didn't encrypt %s's home folder: %s", name, resp.Error.Message)
	default:
		fmt.Fprintf(out, "Your home folder wasn't encrypted: %s\n", describe(resp, err))
		fmt.Fprintf(out, "It will be tried again the next time you sign in. To stop waiting to encrypt it: %s encryption off %s\n", core.CLIName, name)
		logf("couldn't encrypt %s's home folder: %s", name, describe(resp, err))
	}
	return false
}

func describe(resp protocol.Response, err error) string {
	switch {
	case err != nil:
		return "the system services stopped answering (" + err.Error() + ")."
	case resp.Error != nil:
		return resp.Error.Message
	}
	return "no answer"
}
