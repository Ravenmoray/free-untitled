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
//
// key and rekey read the key file in UT_HOME_KEYS (/home/.keys) and need
// nothing else, so signing in works even while the system services
// don't.  They exit 1 when the password doesn't open the key.
//
// sign-in asks the system services; what it prints is shown to the
// person signing in.  Nothing there is a reason to refuse a sign-in, so it
// exits 0, or 10 once it has shown them a recovery key, for pam_ut_home
// to wait until they have written it down.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/syslog"
	"os"
	"path/filepath"
	"strings"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/cli"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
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
		fmt.Fprintln(os.Stderr, "usage: ut-home key|rekey|sign-in")
		os.Exit(2)
	}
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
	case "sign-in":
		socket := os.Getenv("UT_SOCKET")
		if socket == "" {
			socket = protocol.DefaultSocket
		}
		c, err := cli.Dial(socket)
		if err != nil {
			logf("can't reach the system services: %v", err)
			return
		}
		defer c.Close()
		if signIn(c, name, string(in), os.Stdout, logf) {
			c.Close()
			os.Exit(exitShownKey)
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: ut-home key|rekey|sign-in")
		os.Exit(2)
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
