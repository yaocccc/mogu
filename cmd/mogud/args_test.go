package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestMalformedBackendOverridesAreRedacted(t *testing.T) {
	const marker = "SYNTHETIC_MARKER"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"missing prefix", []string{"--backend-arg", "pi=--api-key", "--backend-arg", marker}},
		{"empty", []string{"--backend-arg", ""}},
		{"empty value", []string{"--backend-arg", marker + "="}},
		{"invalid prefix", []string{"--backend-arg==" + marker}},
		{"bin", []string{"--backend-bin", marker}},
		{"root", []string{"--backend-root=" + marker}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out, stderr bytes.Buffer
			err := run(t.Context(), tc.args, &out, &stderr)
			if err == nil || !strings.Contains(err.Error(), "ID=VALUE") {
				t.Fatal("expected an override syntax error")
			}
			for channel, message := range map[string]string{"error": err.Error(), "stderr": stderr.String(), "stdout": out.String()} {
				if strings.Contains(message, marker) || strings.Contains(message, "--api-key") {
					t.Errorf("override leaked via %s", channel)
				}
			}
		})
	}
}
