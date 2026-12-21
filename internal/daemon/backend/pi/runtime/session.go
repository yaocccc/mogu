package runtime

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SessionAgentDir resolves the same default and missing suffix as Start. It does not create directories.
func SessionAgentDir(agent string) (string, error) {
	if agent == "" {
		agent = os.Getenv("PI_CODING_AGENT_DIR")
	}
	if agent == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		agent = filepath.Join(home, ".pi", "agent")
	}
	return canonicalMissingPath(agent)
}

// Resolve existing ancestors as well as a not-yet-created native session. The
// leaf itself is checked separately so file operations cannot follow symlinks.
func canonicalMissingPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	var suffix []string
	for {
		resolved, err := filepath.EvalSymlinks(abs)
		if err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", err
		}
		suffix = append(suffix, filepath.Base(abs))
		abs = parent
	}
}

// NewSessionPath selects a native filename without creating it. The daemon
// can reserve the handle before Start launches the writer.
func NewSessionPath(agent, cwd string) (string, error) {
	cwd, err := filepath.Abs(cwd)
	if err != nil {
		return "", err
	}
	encoded := "--" + strings.NewReplacer("/", "-", "\\", "-", ":", "-").Replace(strings.TrimLeft(cwd, "/\\")) + "--"
	var id [16]byte
	rand.Read(id[:])
	stamp := strings.ReplaceAll(time.Now().UTC().Format("2006-01-02T15-04-05.000Z"), ".", "-")
	return filepath.Join(agent, "sessions", encoded, stamp+fmt.Sprintf("_%x.jsonl", id)), nil
}
func prepareSessionConfig(cfg Config) (Config, error) {
	// Session selection belongs to the runtime, not to pass-through CLI flags.
	for _, arg := range cfg.Args {
		name, _, _ := strings.Cut(arg, "=")
		switch name {
		case "--session", "--session-dir", "--continue", "-c", "--resume", "-r", "--no-session", "--mode":
			return cfg, fmt.Errorf("runtime owns session selection; pass-through flag %q is not allowed", name)
		}
	}
	if cfg.NoSession {
		cfg.SessionFile = ""
		return cfg, nil
	}
	reserved := cfg.SessionFile
	agent, err := SessionAgentDir(cfg.AgentDir)
	if err != nil {
		return cfg, err
	}
	cfg.AgentDir = agent
	if cfg.SessionFile == "" {
		cfg.SessionFile, err = NewSessionPath(agent, cfg.Cwd)
		if err != nil {
			return cfg, err
		}
	} else if !filepath.IsAbs(cfg.SessionFile) && cfg.Cwd != "" {
		cfg.SessionFile = filepath.Join(cfg.Cwd, cfg.SessionFile)
	}
	// Resolve ancestors only: never follow a symlink at the leaf.
	dir, name := filepath.Split(cfg.SessionFile)
	if name == "" || name == "." || name == ".." {
		return cfg, errors.New("session filename is required")
	}
	dir, err = canonicalMissingPath(dir)
	if err != nil {
		return cfg, err
	}
	cfg.SessionFile = filepath.Join(dir, name)
	if cfg.CreateSession != nil && cfg.SessionFile != reserved {
		return cfg, errors.New("reserved session path changed before creation")
	}
	return cfg, nil
}

// Pi initializes the native header in an empty file. Create it exclusively
// so a path that appeared since selection cannot silently become our session.
func prepareSessionFile(path string, create func(os.FileInfo) error) (info os.FileInfo, created bool, err error) {
	if create == nil {
		info, err = os.Lstat(path)
		if err == nil {
			if !info.Mode().IsRegular() {
				return nil, false, errors.New("session file must be regular and cannot be a symlink")
			}
			return info, false, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, false, err
		}
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, false, err
	}
	info, err = f.Stat()
	if err == nil && create != nil {
		// Pin the inode across lease verification, even if the path is unlinked.
		err = create(info)
	}
	return info, true, errors.Join(err, f.Close())
}
