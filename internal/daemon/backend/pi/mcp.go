package pi

import (
	_ "embed"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sync"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

//go:embed mcp.mjs
var mcpExtension []byte

// Keep the extension reloadable for the life of the writer. Its source,
// argv and environment contain no credential, even if Pi logs them.
func installMCP(cfg *rpc.Config, r driver.OpenRequest, tools []string) (questionnaire.Inbox, error) {
	var inbox questionnaire.Inbox
	grant := mcp.Grant{Tools: tools}
	if tools[0] == "ask_question" {
		inbox = make(questionnaire.Inbox)
		grant.Ask, grant.Tools = inbox.Ask, tools[1:]
	}
	endpoint, token, revoke, err := r.IssueMCP(grant)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "mogu-mcp-")
	if err != nil {
		revoke()
		return nil, err
	}
	cfg.OnExit = sync.OnceFunc(func() {
		revoke()
		_ = os.RemoveAll(dir)
	})
	ext, err := filepath.Abs(filepath.Join(dir, "mogu.js"))
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(map[string]any{"endpoint": endpoint, "token": token, "tools": tools})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "connection.json"), data, 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(ext, mcpExtension, 0600); err != nil {
		return nil, err
	}
	cfg.Args = slices.Concat(cfg.Args, []string{"--extension", ext})
	return inbox, nil
}
