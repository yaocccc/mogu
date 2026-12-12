package session

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/extensions/sessionview"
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
			if path == "github.com/yaocccc/mogu/internal/daemon/extensions" || strings.HasPrefix(path, "github.com/yaocccc/mogu/internal/daemon/extensions/") {
				t.Errorf("session must use neutral projection injection: %s -> %s", name, path)
			}
		}
	}
}

func TestExtensionHistoryUsesReconciledResultDetails(t *testing.T) {
	var s State
	s.SetExtensionProjection(&sessionview.State{})
	root := planEntry("root", "null", pendingPlan)
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+root+`],"leafId":"root"}`)))
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"toolResult","toolName":"update_plan","toolCallId":"live","details":{"plan":` + donePlan + `}}}`))
	revision := s.PlanRevision
	// Native history can omit details already known from the live result.
	result := `{"type":"message","id":"result","parentId":"root","message":{"role":"toolResult","toolName":"update_plan","toolCallId":"live","content":"saved"}}`
	require.NoError(t, s.LoadEntries(json.RawMessage(`{"entries":[`+root+`,`+result+`],"leafId":"result"}`)))
	if len(s.Plan) != 1 || s.Plan[0].Status != "completed" || s.PlanRevision != revision {
		t.Fatalf("reconciliation discarded live details: %#v revision=%d", s.Plan, s.PlanRevision)
	}
}

func TestInvalidHistoryCannotPartiallyInstallExtensionSnapshot(t *testing.T) {
	var s State
	s.SetExtensionProjection(&sessionview.State{})
	s.Apply(json.RawMessage(`{"type":"message_end","message":{"role":"toolResult","toolName":"update_plan","toolCallId":"live","details":{"plan":` + donePlan + `}}}`))
	revision := s.PlanRevision
	root := planEntry("old", "null", pendingPlan)
	invalid := `{"type":"message","id":"bad","parentId":"old","message":"not a message object"}`
	if err := s.LoadEntries(json.RawMessage(`{"entries":[` + root + `,` + invalid + `],"leafId":"bad"}`)); err == nil {
		t.Fatal("invalid native history was accepted")
	}
	if len(s.Plan) != 1 || s.Plan[0].Status != "completed" || s.PlanRevision != revision {
		t.Fatal("failed native load committed a provisional extension projection")
	}
}
