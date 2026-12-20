package pirpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// StartFresh is only for ordinary reserved Pi drafts. A lease identifies the
// descriptor created here, never a file found later at the reserved path.
func StartFresh(ctx context.Context, cfg rpc.Config, singleLink func(os.FileInfo) bool, recordLease func(os.FileInfo) error) (*rpc.Client, os.FileInfo, error) {
	var selected os.FileInfo
	cfg.CreateSession = func(created os.FileInfo) error {
		selected = created
		if !created.Mode().IsRegular() || created.Size() != 0 || !singleLink(created) {
			return driver.ErrHistory
		}
		check := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			dir := filepath.Dir(cfg.SessionFile)
			resolved, err := filepath.EvalSymlinks(dir)
			if err != nil || resolved != dir {
				return driver.ErrHistory
			}
			st, err := os.Lstat(cfg.SessionFile)
			if err != nil || !st.Mode().IsRegular() || !singleLink(st) || !session.SameFileVersion(created, st) {
				return driver.ErrHistory
			}
			return nil
		}
		if err := check(); err != nil {
			return err
		}
		if err := recordLease(created); err != nil {
			return err
		}
		return check()
	}
	c, err := rpc.Start(cfg)
	return c, selected, err
}

// Start rechecks the selected file (same inode, not truncated, matching
// header) before Pi resumes it.
// The returned identity also reflects a check made before a later startup error.
func Start(bin, cwd, dir, file, id string, args []string, selected os.FileInfo) (*rpc.Client, os.FileInfo, error) {
	c, err := rpc.Start(rpc.Config{Bin: bin, Cwd: cwd, AgentDir: dir, SessionFile: file, Args: args, ResumeThinking: func(file string) (string, error) {
		st, e := os.Lstat(file)
		if e != nil {
			return "", e
		}
		if selected != nil && (!os.SameFile(selected, st) || st.Size() < selected.Size()) {
			return "", errors.New("selected session file replaced or truncated")
		}
		if id != "" && st.Size() > 0 {
			if _, e = session.ReadHeader(file, id); e != nil {
				return "", e
			}
		}
		selected = st
		return session.BlankSessionThinking(file)
	}})
	return c, selected, err
}

// HasConversation reports whether a session log holds a user or assistant
// message (Pi's own rule for when a session is worth a file). Unreadable or
// malformed content counts as a conversation, so it is never removed.
func HasConversation(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	for line := range bytes.Lines(raw) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e struct {
			Type    string
			Message *struct{ Role string }
		}
		if json.Unmarshal(line, &e) != nil || e.Type == "" {
			return true
		}
		if e.Type == "message" && (e.Message == nil || strings.TrimSpace(e.Message.Role) == "" ||
			e.Message.Role == "user" || e.Message.Role == "assistant") {
			return true
		}
	}
	return false
}
