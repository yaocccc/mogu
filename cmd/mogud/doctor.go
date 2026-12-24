package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
)

// The report already explains the failure, including in JSON mode.
var errDoctorIssues = errors.New("local checks failed")

type doctorReport struct {
	OK             bool                  `json:"ok"`
	StateDir       string                `json:"stateDir"`
	Config         string                `json:"config"`
	DefaultBackend string                `json:"defaultBackend,omitempty"`
	Backends       []daemon.BackendCheck `json:"backends"`
	Plugins        []pluginCheck         `json:"plugins,omitempty"`
	Problem        string                `json:"problem,omitempty"`
	Scope          string                `json:"scope"`
}

type pluginCheck struct {
	ID      string `json:"id"`
	Problem string `json:"problem,omitempty"`
}

func runDoctor(args []string, out, stderr io.Writer) error {
	flags := flag.NewFlagSet("mogud doctor", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("state-dir", "", "private mogud state directory")
	asJSON := flags.Bool("json", false, "write the local checks as JSON")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("usage: mogud doctor [--state-dir DIR] [--json]")
	}
	r := doctorReport{
		StateDir: "not checked", Config: "not checked", Backends: []daemon.BackendCheck{},
		Scope: "Offline checks only. Daemon connectivity, login, models and inference are not verified.",
	}
	r.Problem = r.check(*dir)
	r.OK = r.Problem == ""
	if *asJSON {
		if err := json.NewEncoder(out).Encode(r); err != nil {
			return err
		}
	} else {
		fmt.Fprintf(out, "State directory: %s\nConfiguration: %s\n", r.StateDir, r.Config)
		if r.DefaultBackend != "" {
			fmt.Fprintln(out, "Default backend:", r.DefaultBackend)
		}
		for _, b := range r.Backends {
			status := "available"
			if !b.Available {
				status = "unavailable"
			}
			if b.Reason != "" {
				status += " - " + b.Reason
			}
			fmt.Fprintf(out, "  %s (%s): %s\n", b.ID, b.Driver, status)
		}
		for _, p := range r.Plugins {
			status := "static checks passed"
			if p.Problem != "" {
				status = p.Problem + " check failed"
			}
			fmt.Fprintf(out, "  Plugin %s: %s\n", p.ID, status)
		}
		if !r.OK {
			fmt.Fprintln(out, "Problem:", r.Problem)
		}
		fmt.Fprintln(out, r.Scope)
	}
	if !r.OK {
		return errDoctorIssues
	}
	return nil
}

// Do not reuse daemon startup here: even taking the lock creates a file.
// Never print config values or parse errors, which can contain credentials.
func (r *doctorReport) check(override string) string {
	dir, err := stateDir(override)
	if err != nil {
		return "Set --state-dir or MOGU_STATE_DIR to the daemon's private directory."
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "Use an absolute --state-dir."
	}
	info, err := os.Lstat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.StateDir = "not created yet"
	case err != nil || !privateStateDir(info):
		r.StateDir = "unsafe or inaccessible"
		return "Use a directory owned by the daemon user, mode 0700, not a symlink."
	default:
		r.StateDir = "private"
	}
	conf, err := daemon.LoadConfig(dir)
	if err != nil {
		r.Config = "invalid or inaccessible"
		return "Check mogud.json syntax, supported fields, file ownership and permissions (0600)."
	}
	r.Config = proto.DaemonConfigFile
	var pluginFailure bool
	for _, id := range conf.Plugins {
		problem := daemon.CheckPlugin(dir, id)
		r.Plugins = append(r.Plugins, pluginCheck{ID: id, Problem: problem})
		pluginFailure = pluginFailure || problem != ""
	}
	if _, err := os.Lstat(filepath.Join(dir, proto.DaemonConfigFile)); errors.Is(err, os.ErrNotExist) {
		r.Config = "defaults (no mogud.json)"
	}
	if len(conf.Listen) > 0 {
		if _, err := parseListen(conf.Listen...); err != nil {
			return "Check listen in mogud.json: use loopback or literal private IPv4 addresses with ports."
		}
	}
	if len(conf.WebListen) > 0 {
		if conf.WebDir == "" {
			return "Check mogud.json: webListen requires webDir."
		}
		if _, err := parseListen(conf.WebListen...); err != nil {
			return "Check webListen in mogud.json: use loopback or literal private IPv4 addresses with ports."
		}
	}
	if conf.WebDir != "" {
		root, err := openWebDir(conf.WebDir)
		if err != nil {
			return "Check webDir in mogud.json: directory must exist and contain index.html."
		}
		_ = root.Close()
	}
	id, checks, err := daemon.CheckBackends(conf)
	if err != nil {
		return "Check backends and defaultBackend in mogud.json: use unique IDs and stores, absolute roots and an enabled default."
	}
	if len(checks) == 0 {
		return "No enabled backends. Enable at least one backend in mogud.json."
	}
	r.DefaultBackend, r.Backends = id, checks
	for _, b := range checks {
		if !b.Available {
			return "Check the daemon user's PATH and native storage directories, or set bin and root for the affected backend in mogud.json."
		}
	}
	if pluginFailure {
		return "Check the affected plugin's source, Lua syntax, private config or saved data. Plugin code was not executed."
	}
	return ""
}
