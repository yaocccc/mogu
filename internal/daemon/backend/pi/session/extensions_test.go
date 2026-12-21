package session

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/sessionview"
	"github.com/yaocccc/mogu/internal/require"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestNativeSessionKeepsOneExtensionCompositionBoundary(t *testing.T) {
	files, err := os.ReadDir(".")
	require.NoError(t, err)
	for _, entry := range files {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		require.NoError(t, err)
		for _, protocol := range []string{"update_plan", "sol-pi-", "web-search-content-ready", "livePlanEntry", "livePlanTool", "parsePlan", "setPlan"} {
			if strings.Contains(string(source), protocol) {
				t.Errorf("%s contains extension implementation %q", name, protocol)
			}
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ImportsOnly)
		require.NoError(t, err)
		for _, spec := range f.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			require.NoError(t, err)
			if path == "github.com/yaocccc/mogu/internal/daemon/backend/pi/sessionview" ||
				path == "github.com/yaocccc/mogu/internal/daemon/extensions" || strings.HasPrefix(path, "github.com/yaocccc/mogu/internal/daemon/extensions/") {
				t.Errorf("session must use neutral projection injection: %s -> %s", name, path)
			}
		}
	}
}

func TestExtensionHistoryUsesReconciledResultDetails(t *testing.T) {
	var s State
	s.SetExtensionProjection(&sessionview.State{})
	const details = `{"note":"live details"}`
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"toolResult","toolName":"custom","toolCallId":"live","details":` + details + `}}`))
	// Native history can omit details already known from the live result.
	result := `{"type":"message","id":"result","parentId":null,"message":{"role":"toolResult","toolName":"custom","toolCallId":"live","content":"saved"}}`
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+result+`],"leafId":"result"}`)))
	require.Thatf(t, len(s.Items) == 1 && string(s.Items[0].Details) == details, "reconciliation discarded live details: %+v", s.Items)
}

func TestInvalidHistoryCannotPartiallyInstallExtensionSnapshot(t *testing.T) {
	var s State
	projection := &ownerProjection{State: &sessionview.State{}}
	s.SetExtensionProjection(projection)
	require.NoError(t, s.LoadEntries(json.RawMessage(preparedHistory)))
	invalid := `{"type":"message","id":"bad","parentId":"old","message":"not a message object"}`
	err := s.LoadEntries(json.RawMessage(`{"entries":[{"type":"compaction","id":"old","parentId":null,"summary":"invalid"},` + invalid + `],"leafId":"bad"}`))
	require.That(t, err != nil, "invalid native history was accepted")
	require.That(t, projection.calls == 1 && len(s.Items) == 2 && s.Items[1].Text == "answer", "failed native load committed a provisional extension projection")
}
