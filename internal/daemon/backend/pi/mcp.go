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
)

//go:embed mcp.mjs
var mcpExtension []byte

// Keep the extension reloadable for the life of the writer. Its source,
// argv and environment contain no credential, even if Pi logs them.
func installMCP(cfg *rpc.Config, r driver.OpenRequest) (questionnaire.Inbox, error) {
	inbox := make(questionnaire.Inbox)
	endpoint, token, revoke, err := r.IssueMCP(inbox.Ask)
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
	data, err := json.Marshal(map[string]string{"endpoint": endpoint, "token": token})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "connection.json"), data, 0600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(ext, mcpExtension, 0600); err != nil {
		return nil, err
	}
	cfg.Args = append(slices.Clone(cfg.Args), "--extension", ext)
	return inbox, nil
}
