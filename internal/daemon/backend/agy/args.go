package agy

import (
	"errors"
	"fmt"
	"strings"
)

var allowedSwitches = map[string]bool{
	"--disable-telemetry": true,
	"--sandbox":           true,
}

// StartupArgs validates explicit startup flags for `agy acp`. Flags that skip
// permission prompts, redirect storage or logs, perform interactive login,
// attach to shared/remote servers, or switch CLI modes are rejected.
func StartupArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for _, raw := range args {
		if raw == "" || strings.ContainsRune(raw, 0) || !strings.HasPrefix(raw, "--") {
			return nil, errors.New("unsupported agy acp startup argument")
		}
		name, _, eq := strings.Cut(raw, "=")
		if !allowedSwitches[name] {
			return nil, fmt.Errorf("unsupported agy acp startup option %q", name)
		}
		if eq {
			return nil, fmt.Errorf("%s does not take a value", name)
		}
		out = append(out, name)
	}
	return out, nil
}
