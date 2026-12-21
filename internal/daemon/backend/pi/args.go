package pi

import (
	"errors"
	"fmt"
	"strings"
)

// StartupArgs accepts only startup configuration options. Mode, session
// and prompt options would bypass the daemon's ownership of the RPC session.
func StartupArgs(args []string) ([]string, error) {
	values := map[string]bool{
		"--provider": true, "--model": true, "--api-key": true, "--system-prompt": true,
		"--append-system-prompt": true, "--name": true, "-n": true, "--models": true,
		"--tools": true, "-t": true, "--exclude-tools": true, "-xt": true, "--thinking": true,
		"--extension": true, "-e": true, "--skill": true, "--prompt-template": true,
		"--theme": true, "--use-theme": true,
	}
	switches := map[string]bool{
		"--no-tools": true, "-nt": true, "--no-builtin-tools": true, "-nbt": true,
		"--no-extensions": true, "-ne": true, "--no-mcp": true, "--no-skills": true, "-ns": true,
		"--no-prompt-templates": true, "-np": true, "--no-themes": true,
		"--no-context-files": true, "-nc": true, "--verbose": true, "--approve": true, "-a": true,
		"--no-approve": true, "-na": true, "--offline": true,
	}
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		name, value, eq := strings.Cut(args[i], "=")
		if switches[name] && !eq {
			out = append(out, name)
			continue
		}
		if !values[name] {
			// Unknown options may themselves be secrets or positional prompts.
			return nil, errors.New("unsupported Pi startup option: mode/session flags and positional prompts must not be passed through")
		}
		if !eq {
			i++
			if i >= len(args) {
				return nil, fmt.Errorf("%s requires a value", name)
			}
			value = args[i]
		}
		if value == "" || strings.ContainsRune(value, 0) {
			return nil, fmt.Errorf("%s requires a nonempty value", name)
		}
		out = append(out, name, value)
	}
	return out, nil
}
