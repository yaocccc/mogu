// Ported from pi-goui internal/extensions/toolrender/boundary_test.go.

package toolviews_test

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestAdaptersDoNotImportHostImplementationsOrIO(t *testing.T) {
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			name, _ := strconv.Unquote(spec.Path.Value)
			// Only the fixed assembly (api.go) may refer to the neutral host
			// provider type and its row helpers.
			if path == "api.go" && name == "github.com/yaocccc/mogu/internal/tui/render" {
				continue
			}
			switch name {
			case "github.com/yaocccc/mogu/internal/tui/render", "github.com/yaocccc/mogu/internal/tui/render/tooldetail", "github.com/yaocccc/mogu/internal/tui", "github.com/yaocccc/mogu/internal/daemon", "os", "os/exec", "net/http":
				t.Errorf("%s imports host implementation or IO %s", path, name)
			}
		}
		return nil
	})
	require.NoError(t, err)
}
