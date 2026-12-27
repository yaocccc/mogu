package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func doctorHome(t *testing.T) string {
	t.Helper()
	dir := daemonHome(t)
	t.Setenv("PI_BIN", "")
	t.Setenv(proto.EnvToken, "DO_NOT_PRINT")
	t.Setenv("PATH", t.TempDir())
	for _, name := range []string{"pi", "codex", "agy"} {
		file := filepath.Join(os.Getenv("PATH"), name)
		require.NoError(t, os.WriteFile(file, []byte("#!/bin/sh\n: > \"$HOME/executed\"\n"), 0700))
	}
	t.Cleanup(func() {
		_, err := os.Stat(filepath.Join(os.Getenv("HOME"), "executed"))
		require.That(t, os.IsNotExist(err), "doctor ran a backend")
	})
	return dir
}

func doctorJSON(t *testing.T, ok bool, args ...string) doctorReport {
	t.Helper()
	var out, stderr bytes.Buffer
	err := run(t.Context(), append([]string{"doctor", "--json"}, args...), &out, &stderr)
	if ok {
		require.NoError(t, err)
	} else {
		require.That(t, errors.Is(err, errDoctorIssues), err)
	}
	require.That(t, stderr.Len() == 0 && !strings.Contains(out.String(), "DO_NOT_PRINT"), "unexpected diagnostic output")
	require.That(t, !strings.Contains(out.String(), `"defaultBackend"`), out.String())
	var r doctorReport
	require.NoError(t, json.Unmarshal(out.Bytes(), &r))
	require.That(t, r.OK == ok && (r.Problem == "") == ok && strings.Contains(r.Scope, "not verified"), r)
	return r
}

func TestDoctorReadOnlyDefaults(t *testing.T) {
	dir := doctorHome(t)
	missing := filepath.Join(dir, "missing")
	r := doctorJSON(t, true, "--state-dir", missing)
	require.That(t, len(r.Backends) == 1 && r.Backends[0].ID == "pi" && r.Backends[0].Available, r)
	cli := filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli")
	for _, path := range []string{missing, filepath.Join(os.Getenv("HOME"), ".pi"), cli} {
		_, err := os.Lstat(path)
		require.That(t, os.IsNotExist(err), path)
	}

	require.NoError(t, os.Mkdir(filepath.Join(os.Getenv("HOME"), ".codex"), 0700))
	r = doctorJSON(t, true)
	require.That(t, len(r.Backends) == 2 && r.Backends[0].ID == "pi" && r.Backends[1].ID == "codex", r)
	require.NoError(t, os.MkdirAll(cli, 0700))
	r = doctorJSON(t, true)
	require.That(t, len(r.Backends) == 3 && r.Backends[0].ID == "pi" && r.Backends[1].ID == "codex" &&
		r.Backends[2].ID == "agy" && r.Backends[2].Available, r)

	require.NoError(t, os.Chmod(cli, 0777))
	r = doctorJSON(t, true)
	require.That(t, len(r.Backends) == 2 && r.Backends[1].ID == "codex", "discovered unsafe CLI storage", r)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.That(t, len(entries) == 0, entries)
}

func TestDoctorDelegateDiscovery(t *testing.T) {
	dir := doctorHome(t)
	writeConfigFile(t, dir, `{"delegates":{"review":{"backend":"codex","model":"p/m","description":"Review changes"}}}`)
	doctorJSON(t, false)
	require.NoError(t, os.Mkdir(filepath.Join(os.Getenv("HOME"), ".codex"), 0700))
	doctorJSON(t, true)
}

func TestDoctorConfiguredBackends(t *testing.T) {
	dir := doctorHome(t)
	require.NoError(t, os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".gemini", "antigravity-cli"), 0700))
	writeConfigFile(t, dir, `{"backends":[{"id":"cx","driver":"codex","enabled":true,"name":"DO_NOT_PRINT"},{"id":"off","driver":"pi"}]}`)
	r := doctorJSON(t, false)
	require.That(t, len(r.Backends) == 1 && r.Backends[0].Reason == "Codex storage unavailable", r)
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("PI_BIN", "absent")
	r = doctorJSON(t, true)
	require.That(t, len(r.Backends) == 1 && r.Backends[0].ID == "cx" && r.Backends[0].Available, r)
	t.Setenv("PATH", t.TempDir())
	var out, stderr bytes.Buffer
	err := run(t.Context(), []string{"doctor"}, &out, &stderr)
	require.That(t, errors.Is(err, errDoctorIssues) && stderr.Len() == 0, err)
	for _, want := range []string{"cx (codex): unavailable", "Codex executable not available", "PATH", "not verified"} {
		require.That(t, strings.Contains(out.String(), want), want, out.String())
	}
	require.That(t, !strings.Contains(out.String(), "DO_NOT_PRINT") && !strings.Contains(out.String(), "Default backend:"), out.String())
}

func TestDoctorProblems(t *testing.T) {
	dir := doctorHome(t)
	for _, config := range []string{
		`{"DO_NOT_PRINT":true}`, `{"defaultBackend":"DO_NOT_PRINT"}`,
	} {
		writeConfigFile(t, dir, config)
		doctorJSON(t, true)
	}
	for _, config := range []string{
		`{`, `{"plugins":["DO_NOT_PRINT/bad"]}`, `{"listen":"DO_NOT_PRINT:8765"}`,
		`{"backends":[]}`, `{"backends":null}`,
		`{"backends":[{"id":"p","driver":"pi","enabled":true,"bin":"DO_NOT_PRINT"}]}`,
	} {
		writeConfigFile(t, dir, config)
		doctorJSON(t, false)
	}
	writeConfigFile(t, dir, `{}`)
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(dir, proto.DaemonConfigFile))
	r := doctorJSON(t, false)
	require.That(t, len(r.Backends) == 1 && r.Backends[0].Reason == "Pi storage unavailable", r)
	require.NoError(t, os.Chmod(dir, 0755))
	r = doctorJSON(t, false)
	require.That(t, strings.Contains(r.Problem, "0700"), r)
}

func TestDoctorPluginsWithoutExecution(t *testing.T) {
	dir := doctorHome(t)
	writeConfigFile(t, dir, `{"plugins":["quota","demo","planUsage"]}`)
	missing := doctorJSON(t, false)
	require.That(t, len(missing.Plugins) == 3, missing)
	for i, id := range []string{"quota", "demo", "planUsage"} {
		require.That(t, missing.Plugins[i].ID == id && missing.Plugins[i].Problem == "source", missing)
	}
	writeConfigFile(t, dir, `{"plugins":["demo"]}`)
	check := func(problem string) {
		t.Helper()
		r := doctorJSON(t, problem == "")
		require.That(t, len(r.Plugins) == 1 && r.Plugins[0].ID == "demo" && r.Plugins[0].Problem == problem, r)
	}
	check("source")
	plugins := filepath.Join(dir, "plugins")
	require.NoError(t, os.Mkdir(plugins, 0700))
	source := filepath.Join(plugins, "demo.lua")
	require.NoError(t, os.WriteFile(source, []byte("DO_NOT_PRINT [invalid"), 0600))
	check("compile")
	// Neither comments nor executing the return table can supply a version.
	for _, code := range []string{
		`error('DO_NOT_PRINT')`,
		`-- @version 1.4.1
		return {id="demo", description="Test", version="2.0", onLoad=function() error('DO_NOT_PRINT') end}`,
	} {
		require.NoError(t, os.WriteFile(source, []byte(code), 0600))
		r := doctorJSON(t, true)
		require.That(t, len(r.Plugins) == 1 && r.Plugins[0].Problem == "", r)
	}
	data := filepath.Join(dir, "plugin-data")
	_, err := os.Stat(data)
	require.That(t, os.IsNotExist(err))
	require.NoError(t, os.Mkdir(data, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(data, "demo.json"), []byte("DO_NOT_PRINT"), 0600))
	check("state")
	require.NoError(t, os.WriteFile(filepath.Join(plugins, "config.json"), []byte("DO_NOT_PRINT"), 0600))
	check("config")
}
