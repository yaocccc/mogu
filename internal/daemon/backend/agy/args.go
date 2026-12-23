package agy

import (
	"errors"
	"fmt"
	"strings"
)

var allowedSwitches = map[string]bool{
	"--disable-telemetry":   true,
	"--sandbox":             true,
	"--process-per-session": true,
}

var allowedValues = map[string]bool{
	"--agent": true,
}

// StartupArgs validates explicit startup flags for `agy acp`. Flags that skip
// permission prompts, redirect storage or logs, perform interactive login,
// attach to shared/remote servers, or switch CLI modes are rejected.
func StartupArgs(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		raw := args[i]
		if raw == "" || strings.ContainsRune(raw, 0) || !strings.HasPrefix(raw, "--") {
			return nil, errors.New("unsupported agy acp startup argument")
		}
		name, value, eq := strings.Cut(raw, "=")
		if allowedSwitches[name] {
			if eq {
				return nil, fmt.Errorf("%s does not take a value", name)
			}
			out = append(out, name)
			continue
		}
		if !allowedValues[name] {
			return nil, fmt.Errorf("unsupported agy acp startup option %q", name)
		}
		if !eq {
			i++
			if i >= len(args) {
				return nil, fmt.Errorf("%s requires a value", name)
			}
			value = args[i]
		}
		if value == "" || strings.ContainsRune(value, 0) || strings.HasPrefix(value, "-") {
			return nil, fmt.Errorf("%s requires a valid value", name)
		}
		out = append(out, name, value)
	}
	return out, nil
}
