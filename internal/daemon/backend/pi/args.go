package pi

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
)

const QuestionTool = "mcp__mogu__ask_question"

var startupValues = map[string]bool{
	"--provider": true, "--model": true, "--api-key": true, "--system-prompt": true,
	"--append-system-prompt": true, "--name": true, "-n": true, "--models": true,
	"--tools": true, "-t": true, "--exclude-tools": true, "-xt": true, "--thinking": true,
	"--extension": true, "-e": true, "--skill": true, "--prompt-template": true,
	"--theme": true, "--use-theme": true,
}

// StartupArgs accepts only startup configuration options. Mode, session
// and prompt options would bypass the daemon's ownership of the RPC session.
func StartupArgs(args []string) ([]string, error) {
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
		if !startupValues[name] {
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

// Pi replaces (rather than accumulates) repeated -xt/--exclude-tools.
// Skip option values even when they look like flags: they may be secrets.
func writerArgs(args, disabled []string) ([]string, bool) {
	var exclude, tools string
	var noTools, noMCP bool
	for i := 0; i < len(args); i++ {
		name, value, eq := strings.Cut(args[i], "=")
		if startupValues[name] && !eq && i+1 < len(args) {
			i++
			value = args[i]
		}
		switch name {
		case "--exclude-tools", "-xt":
			exclude = value
		case "--tools", "-t":
			tools = value
		case "--no-tools", "-nt":
			noTools = true
		case "--no-mcp":
			noMCP = true
		}
	}
	if len(disabled) > 0 {
		if exclude != "" {
			exclude += ","
		}
		exclude += strings.Join(disabled, ",")
		args = append(slices.Clone(args), "--exclude-tools", exclude)
	}
	for entry := range strings.SplitSeq(exclude, ",") {
		if matchesQuestion(strings.TrimSpace(entry)) {
			return args, false
		}
	}
	// Pi keeps MCP tools unless the allowlist is empty or names MCP tools.
	filterMCP := noTools && tools == ""
	for entry := range strings.SplitSeq(tools, ",") {
		entry = strings.TrimSpace(entry)
		if matchesQuestion(entry) {
			return args, !noMCP
		}
		filterMCP = filterMCP || strings.HasPrefix(entry, "mcp__")
	}
	return args, !noMCP && !filterMCP
}

func matchesQuestion(pattern string) bool {
	// Pi only treats '*' as special, not the other path.Match metacharacters.
	if strings.ContainsAny(pattern, "?[\\") {
		return false
	}
	match, _ := path.Match(pattern, QuestionTool)
	return match
}
