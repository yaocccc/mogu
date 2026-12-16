package pirpc

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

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
