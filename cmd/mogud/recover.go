package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/yaocccc/mogu/internal/daemon/runtime"
)

const recoverUsage = `usage: mogud recover-pi --confirm-no-writers <session.jsonl>

Clear the recorded unclean shutdown of one Pi session that stays read-only
after its writer exited unexpectedly (for example "signal: interrupt ... Pi
launcher exited before controlled shutdown"). Run it on the daemon host as the
same user, only after confirming the old mogud, Pi and every leftover or
detached process writing this session have exited. If unsure, do not run it.
Every check fails closed; the lock file is never deleted. Reopen the tab
afterwards; nothing is resent.`

func runRecoverPi(args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud recover-pi", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprintln(stderr, recoverUsage) }
	confirm := flags.Bool("confirm-no-writers", false, "confirm that no process can still write the session")
	if err := flags.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if !*confirm || flags.NArg() != 1 || flags.Arg(0) == "" {
		flags.Usage()
		return errors.New("recover-pi needs --confirm-no-writers and exactly one session file")
	}
	if err := runtime.RecoverPiSession(flags.Arg(0)); err != nil {
		return fmt.Errorf("recover-pi: %w", err)
	}
	fmt.Fprintln(out, "session recovered; reopen its tab")
	return nil
}
