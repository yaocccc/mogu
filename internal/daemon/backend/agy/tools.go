package agy

import (
	_ "embed"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
)

const disabledToolsEnv = "MOGU_AGY_DISABLED_TOOLS"

//go:embed hooks.json
var toolHookTemplate []byte

// ToolHookEnabled reports whether the matching native hook was present at startup.
func (d *Driver) ToolHookEnabled() bool { return d.toolHookEnabled }

func detectToolHook(geminiDir string) bool {
	python, err := exec.LookPath("python3")
	if err != nil || !filepath.IsAbs(python) {
		return false
	}

	const maxSize = 1 << 20
	data, _, err := fsutil.ReadRootFile(geminiDir, filepath.Join("config", "hooks.json"), maxSize, nil)
	if err != nil || !utf8.Valid(data) {
		return false
	}

	want := toolHookEntry(toolHookTemplate)
	return want != nil && reflect.DeepEqual(toolHookEntry(data), want)
}

func toolHookEntry(data []byte) any {
	var entries map[string]json.RawMessage
	var entry any
	if json.Unmarshal(data, &entries) != nil || json.Unmarshal(entries["mogu-tools"], &entry) != nil {
		return nil
	}
	return entry
}
