//go:build linux

package daemon_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// A rename advances the live Pi branch without appending a message.
// Handing off to a second Pi instance must still export that branch once.
func TestR5NativeMetadataHandoff(t *testing.T) {
	ctx := t.Context()
	var src, dst *pi.Driver
	f := setupWith(t, "testdata/handoff_pi.py", func(c *daemon.Config) {
		c.NoPlanUsage = true
		c.StateDir = c.Cwd + "/state"
		targetDir := c.Cwd + "/other-pi"
		for _, dir := range []string{c.AgentDir, targetDir} {
			require.NoError(t, os.MkdirAll(dir, 0700))
			writeTransferModels(t, dir, 65536)
		}
		var err error
		src, err = pi.New(pi.Config{Bin: c.Pi, AgentDir: c.AgentDir})
		require.NoError(t, err)
		dst, err = pi.New(pi.Config{Bin: c.Pi, AgentDir: targetDir, Args: []string{"--fixture-reserved"}})
		require.NoError(t, err)
		c.Backends, err = driver.NewRegistry(driver.Instance{ID: "pi", Kind: "pi", Driver: src, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true, LiveRename: true}}, driver.Instance{ID: "other", Kind: "pi", Driver: dst, Health: driver.Ready, Capabilities: driver.Capabilities{SetModel: true}})
		require.NoError(t, err)
	})
	w := recoveryPeer(t, f)
	pv := callResult[proto.ModelsPreviewResult](w, "models.preview", map[string]string{"cwd": f.root})
	routes := map[string]string{"pi": routeIDFor(pv, "pi", "fixture-model"), "other": routeIDFor(pv, "other", "fixture-model")}
	opened := callResult[proto.SessionOpened](w, "session.new", map[string]string{"creationId": "initial", "cwd": f.root, "routeId": routes["pi"]})
	handle := opened.Session.Session
	meta := w.snapshot(handle).Meta
	v := meta.SelectionVersion
	params := func(op, route, body string) map[string]any {
		return map[string]any{"session": handle, "operationId": op, "intent": "next", "text": body, "routeId": routes[route], "expectedSelectionVersion": v}
	}
	var op proto.OperationStatus
	poll := func(id string) {
		w.waitCompleted(t, &op, id, 5*time.Second, id)
	}
	const pw = "samplePW42"
	const ordinary = "git push -u https://example.test/repo main"
	const body = "curl -su one:" + pw + " -sSu one:" + pw + " -Lu one:" + pw + " -suone:" + pw + " example.test\n" + ordinary
	w.call("session.submit", params("source", "pi", body), &op)
	poll("source")
	meta = w.snapshot(handle).Meta
	idx, err := catalog.Open(f.root + "/state")
	require.NoError(t, err)
	defer idx.Close()
	m, err := idx.CurrentMember(ctx, meta.LogicalID)
	require.NoError(t, err)
	history, err := src.ReadHistory(ctx, m.Key, driver.Span{})
	require.NoError(t, err)
	w.call(proto.MethodSessionsRename, proto.SessionsRenameParams{File: opened.Session.File, Name: "live metadata"}, nil)
	suffix, err := src.ReadHistory(ctx, m.Key, driver.Span{After: history.Through})
	require.NoError(t, err)
	require.That(t, starts(t, f.root) == 1 && w.snapshot(handle).Meta.Phase == proto.PhaseLive &&
		suffix.Through != history.Through && len(suffix.Records) == 0, "expected live metadata beyond the last message")
	sel := callResult[proto.SelectionResult](w, proto.MethodSessionSelectRoute, proto.SelectRouteParams{Session: handle, RouteID: routes["other"], ExpectedSelectionVersion: &v})
	v = sel.SelectionVersion
	req := params("first", "other", "continue")
	w.call(proto.MethodSessionSubmit, req, &op)
	require.That(t, op.State == "accepted" && op.LogicalID == meta.LogicalID && op.TargetLogicalID != "" && op.TargetLogicalID != meta.LogicalID, op)
	poll("first")
	require.That(t, callResult[proto.OperationStatus](w, proto.MethodSessionSubmit, req) == op, "replay changed receipt")
	member, err := idx.CurrentMember(ctx, op.TargetLogicalID)
	require.That(t, err == nil && member.Instance == "other" && member.Key != m.Key, err, member)
	target, err := dst.ReadHistory(ctx, member.Key, driver.Span{})
	require.NoError(t, err)
	require.That(t, len(target.Records) == 2, "duplicate or missing target prompt")
	prompt := target.Records[0].Text
	require.That(t, !strings.Contains(prompt, pw) && strings.Count(prompt, "[redacted]") == 4 &&
		strings.Contains(prompt, ordinary) && strings.HasSuffix(prompt, "continue"), "unsafe or incomplete native target prompt")
}
