package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/Ravenmoray/free-untitled/distro/services/internal/core"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/homekey"
	"github.com/Ravenmoray/free-untitled/distro/services/internal/protocol"
)

// After a new recovery key is shown, the person types its last two
// groups back, to check they've written it down: up to three times,
// with the key shown again after a wrong answer.  The setup assistant,
// ut at a terminal and pam_ut_home(8) at sign-in all ask the same way.
const (
	typeBackPrompt = "To check you've written it down, type its last two groups: "
	typeBackGroups = 2
	typeBackTries  = 3
)

// typeBackInput is where ut reads the typed-back key: the terminal, or
// nil when standard input isn't one.
var typeBackInput = func() *bufio.Reader {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}
	return bufio.NewReader(os.Stdin)
}

// shownRecoveryKey is the recovery key in a command's data, if any.
func shownRecoveryKey(data json.RawMessage) string {
	var d struct {
		RecoveryKey string `json:"recovery_key"`
	}
	if len(data) == 0 || json.Unmarshal(data, &d) != nil {
		return ""
	}
	return d.RecoveryKey
}

// checkWrittenDown asks for the end of recoveryKey, just shown for
// name's home folder, and says whether it was typed back right; if it
// was, it records that with c, so the key isn't asked about again for a
// while.  A key that wasn't stays unchecked, so it's asked about sooner.
// It returns errStopped if the input ends.
func checkWrittenDown(c caller, in *bufio.Reader, out io.Writer, name, recoveryKey string) (bool, error) {
	for try := 1; ; try++ {
		fmt.Fprint(out, "\n"+typeBackPrompt)
		line, err := in.ReadString('\n')
		if err != nil && (err != io.EOF || line == "") {
			fmt.Fprintln(out)
			fmt.Fprintln(out, makeNewOne(name))
			return false, errStopped
		}
		if homekey.RecoveryKeyEndsWith(recoveryKey, strings.TrimRight(line, "\r\n"), typeBackGroups) {
			fmt.Fprintln(out, "That's right.")
			recordChecked(c, out, name, recoveryKey)
			return true, nil
		}
		if try == typeBackTries {
			fmt.Fprintln(out, makeNewOne(name))
			return false, nil
		}
		fmt.Fprintf(out, "That isn't how it ends. Here it is again; check what you wrote:\n\n  %s\n", recoveryKey)
	}
}

// recordChecked records that name's recovery key was checked.
func recordChecked(c caller, out io.Writer, name, recoveryKey string) {
	resp, err := c.Do(protocol.Request{Op: protocol.OpCall, Command: "encryption check-recovery-key",
		Args: map[string]string{"name": name, "recovery-key": recoveryKey}})
	switch {
	case err != nil:
		fmt.Fprintf(out, "That couldn't be recorded, so you'll be asked about the key again: %v\n", err)
	case !resp.OK && resp.Error != nil:
		fmt.Fprintf(out, "That couldn't be recorded, so you'll be asked about the key again: %s\n", resp.Error.Message)
	}
}

func makeNewOne(name string) string {
	return fmt.Sprintf("Make a new recovery key once you can write it down: %s encryption new-recovery-key %s", core.CLIName, name)
}
