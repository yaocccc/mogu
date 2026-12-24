package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

const pairUsage = `usage: mogud pair [--state-dir DIR] [--url URL] [--web-url URL]
       mogud pair <command> [--state-dir DIR]

With no subcommand, opens an interactive pairing window (PIN, link and QR code).

Subcommands (non-interactive management):
  list            list paired devices
  revoke ID       revoke a paired device and disconnect it
  open            open a pairing window and print a one-time invite code
  status          show the pending request: device label and 6-digit check code
  approve CODE    approve the pending request with the 6-digit check code
  cancel          close the pairing window and reject any pending request

All commands talk only to the private socket in the state directory.`

var checkCode = regexp.MustCompile(`^[0-9]{6}$`)

func isPairSubcommand(s string) bool {
	switch s {
	case "open", "status", "approve", "cancel", "list", "revoke":
		return true
	}
	return false
}

// runPair implements "mogud pair". With no subcommand it enters interactive
// pairing directly; subcommands keep non-interactive and device management flows.
func runPair(ctx context.Context, args []string, in *os.File, out, stderr io.Writer) error {
	if len(args) == 0 {
		return runPairWait(ctx, nil, in, out, stderr)
	}
	cmd, cmdArgs := splitPairSubcommand(args)
	if cmd == "" {
		if strings.HasPrefix(args[0], "-") {
			return runPairWait(ctx, args, in, out, stderr)
		}
		fmt.Fprintln(stderr, pairUsage)
		return fmt.Errorf("unknown pair command %q", oneLine(args[0]))
	}
	flags := flag.NewFlagSet("mogud pair "+cmd, flag.ContinueOnError)
	flags.SetOutput(stderr)
	dirFlag := flags.String("state-dir", "", "private mogu daemon state directory")
	flags.Usage = func() { fmt.Fprintln(stderr, pairUsage) }
	if err := flags.Parse(cmdArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	rest := flags.Args()
	want := 0
	if cmd == "approve" || cmd == "revoke" {
		want = 1
	}
	if len(rest) != want {
		fmt.Fprintln(stderr, pairUsage)
		return fmt.Errorf("mogud pair %s: wrong number of arguments", oneLine(cmd))
	}
	dir, err := stateDir(*dirFlag)
	if err != nil {
		return err
	}
	c := pairClient(filepath.Join(dir, proto.LocalSocketFile))
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	switch cmd {
	case "open":
		var r proto.PairingOpened
		if err := c.do(ctx, http.MethodPost, proto.PairingOpenPath, nil, &r); err != nil {
			return err
		}
		fmt.Fprintf(out, "Invite code: %s\nExpires in: %s\n", oneLine(r.Invite), until(r.ExpiresAt))
		fmt.Fprintln(out, "Enter it on the device, then compare the check code with \"mogud pair status\" and run \"mogud pair approve CODE\".")
	case "status":
		var r proto.PairingStatus
		if err := c.do(ctx, http.MethodGet, proto.PairingStatusPath, nil, &r); err != nil {
			return err
		}
		fmt.Fprintf(out, "State: %s\n", oneLine(r.State))
		if r.State == proto.PairPending {
			fmt.Fprintf(out, "Device: %s\nCheck code: %s\n", oneLine(r.Label), oneLine(r.Check))
		}
		if r.ExpiresAt > 0 {
			fmt.Fprintf(out, "Expires in: %s\n", until(r.ExpiresAt))
		}
	case "approve":
		if !checkCode.MatchString(rest[0]) {
			return errors.New("the check code is 6 digits, as shown by \"mogud pair status\" and on the device")
		}
		if err := c.do(ctx, http.MethodPost, proto.PairingApprovePath, proto.PairingApprove{Check: rest[0]}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Device approved.")
	case "cancel":
		if err := c.do(ctx, http.MethodPost, proto.PairingCancelPath, nil, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Pairing window closed.")
	case "list":
		var r proto.PairingDevices
		if err := c.do(ctx, http.MethodGet, proto.PairingDevicesPath, nil, &r); err != nil {
			return err
		}
		if len(r.Devices) == 0 {
			fmt.Fprintln(out, "No paired devices.")
		}
		for _, d := range r.Devices {
			fmt.Fprintf(out, "%s\t%s\n", oneLine(d.ID), oneLine(d.Label))
		}
	case "revoke":
		if err := c.do(ctx, http.MethodPost, proto.PairingRevokePath, proto.PairingRevoke{ID: rest[0]}, nil); err != nil {
			return err
		}
		fmt.Fprintln(out, "Device revoked.")
	default:
		fmt.Fprintln(stderr, pairUsage)
		return fmt.Errorf("unknown pair command %q", oneLine(cmd))
	}
	return nil
}

// splitPairSubcommand supports both "mogud pair list --state-dir DIR" and
// "mogud pair --state-dir DIR list".
func splitPairSubcommand(args []string) (cmd string, rest []string) {
	if isPairSubcommand(args[0]) {
		return args[0], args[1:]
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--state-dir" || a == "-state-dir" {
			i++
			continue
		}
		if strings.HasPrefix(a, "--state-dir=") || strings.HasPrefix(a, "-state-dir=") {
			continue
		}
		if isPairSubcommand(a) {
			return a, append(append([]string(nil), args[:i]...), args[i+1:]...)
		}
		return "", nil
	}
	return "", nil
}

type controlClient struct{ hc *http.Client }

func pairClient(socket string) controlClient { return controlClient{endpoint.UnixClient(socket)} }

func (c controlClient) do(ctx context.Context, method, path string, body, result any) error {
	var in io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, in)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return errors.New("cannot reach mogud on its private socket; is it running with this --state-dir?")
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		msg := string(data)
		if json.Unmarshal(data, &e) == nil && e.Error != "" {
			msg = e.Error
		} else if resp.StatusCode == http.StatusNotFound {
			msg = "this mogud does not support pairing; restart it with the current version"
		}
		if msg = oneLine(msg); len([]rune(msg)) > 200 {
			msg = string([]rune(msg)[:200]) + "…"
		}
		return fmt.Errorf("mogud refused (HTTP %d): %s", resp.StatusCode, msg)
	}
	if result != nil {
		if err = json.Unmarshal(data, result); err != nil {
			return errors.New("invalid reply from mogud")
		}
	}
	return nil
}

// oneLine removes control and bidi characters from text that may come from
// a device (its label) before printing it to the host terminal.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

func until(ms int64) string {
	d := time.Until(time.UnixMilli(ms)).Round(time.Second)
	if d <= 0 {
		return "expired"
	}
	return d.String()
}
