package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Recovery success is covered in internal/daemon/runtime. Here only argument
// handling is checked, against an isolated HOME without a lock registry.
func TestRecoverPiArguments(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	registry := filepath.Join(home, ".config", "mogu")
	session := filepath.Join(t.TempDir(), "s.jsonl")
	for _, args := range [][]string{
		{"recover-pi"},
		{"recover-pi", session},
		{"recover-pi", "--confirm-no-writers"},
		{"recover-pi", "--confirm-no-writers", ""},
		{"recover-pi", "--confirm-no-writers", session, session},
		{"recover-pi", "--help"},
		{"recover-pi", "--confirm-no-writers", "--help", session},
	} {
		var out, stderr bytes.Buffer
		err := run(t.Context(), args, &out, &stderr)
		if !strings.Contains(stderr.String(), "usage: mogud recover-pi") || strings.Contains(out.String(), "recovered") {
			t.Fatalf("%q: err=%v out=%q stderr=%q", args, err, out.String(), stderr.String())
		}
		if help := strings.Contains(strings.Join(args, " "), "--help"); (err == nil) != help || (err != nil && !strings.Contains(err.Error(), "needs --confirm-no-writers")) {
			t.Fatalf("%q: err=%v", args, err)
		}
	}
	var out bytes.Buffer
	err := run(t.Context(), []string{"recover-pi", "--confirm-no-writers", session}, &out, &bytes.Buffer{})
	if err == nil || !strings.HasPrefix(err.Error(), "recover-pi: ") || out.Len() != 0 {
		t.Fatalf("recovery without a registry: %v %q", err, out.String())
	}
	if _, err := os.Stat(registry); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recover-pi created the registry: %v", err)
	}
}

func TestUsageMentionsRecoverPi(t *testing.T) {
	var stderr bytes.Buffer
	if err := run(t.Context(), []string{"--help"}, &bytes.Buffer{}, &stderr); err != nil || !strings.Contains(stderr.String(), "mogud recover-pi --confirm-no-writers") {
		t.Fatalf("%v %q", err, stderr.String())
	}
}
