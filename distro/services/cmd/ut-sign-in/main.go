// Command ut-sign-in encrypts a person's home folder as they sign in at
// the computer, when they or an administrator asked for that with
// "ut encryption on NAME --at-sign-in".  The password is at hand then,
// and the home folder isn't in use yet.
//
// pam_ut_sign_in(8) runs it as root as the session starts, for a person
// whose home folder is waiting to be encrypted, before pam_zfs_key
// unlocks it.  The password comes on standard input and the account
// name in PAM_USER.  What it prints is shown to the person signing in.
// It always exits 0: nothing here is a reason to refuse a sign-in.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log/syslog"
	"os"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/cli"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
)

func main() {
	in, _ := io.ReadAll(io.LimitReader(os.Stdin, 64<<10))
	password := string(in)
	logf := func(format string, a ...any) {}
	// At info, so it goes to auth.log and not the console being signed
	// in at.
	if w, err := syslog.New(syslog.LOG_AUTH|syslog.LOG_INFO, "ut-sign-in"); err == nil {
		defer w.Close()
		logf = func(format string, a ...any) { w.Info(fmt.Sprintf(format, a...)) }
	}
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
	signIn(c, os.Getenv("PAM_USER"), password, os.Stdout, logf)
}

// caller sends a request to the system services.
type caller interface {
	Do(protocol.Request) (protocol.Response, error)
}

// signIn encrypts name's home folder if that's waiting to be done.  The
// password is only sent when it is.
func signIn(c caller, name, password string, out io.Writer, logf func(string, ...any)) {
	resp, err := c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption status"})
	if err != nil || !resp.OK {
		logf("can't read the encryption status: %v", describe(resp, err))
		return
	}
	var status struct {
		Homes []struct {
			User     string `json:"user"`
			AtSignIn bool   `json:"encrypt_at_sign_in"`
		} `json:"homes"`
	}
	if err := json.Unmarshal(resp.Data, &status); err != nil {
		logf("can't read the encryption status: %v", err)
		return
	}
	waiting := false
	for _, h := range status.Homes {
		waiting = waiting || (h.User == name && h.AtSignIn)
	}
	if !waiting {
		return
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
		fmt.Fprintln(out, "Your home folder is encrypted. It unlocks when you sign in with your password, and locks when you sign out. If you forget your password, the files can't be recovered.")
		logf("encrypted %s's home folder", name)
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
