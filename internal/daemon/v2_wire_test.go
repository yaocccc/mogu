//go:build linux

package daemon_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestV2BaselineWire(t *testing.T) {
	t.Parallel()
	fk := drivertest.New(drivertest.Config{
		Kind:      "fake",
		Namespace: "v2",
		Models:    []driver.Model{{Provider: "test", ID: "fixture-model"}},
	})
	reg, err := driver.NewRegistry(driver.Instance{ID: "fake", Kind: "fake", Driver: fk, Health: driver.Ready})
	require.NoError(t, err)
	f := newWireDaemon(t, func(c *daemon.Config) { c.Backends = reg })
	fk.Seed("v2-window", f.root, "m", []driver.Record{{ID: "m", Role: "user", Text: strings.Repeat("x", 80<<10)}})
	w := f.connect(t)
	preview := callResult[proto.ModelsPreviewResult](w, proto.MethodModelsPreview, proto.ModelsPreviewParams{Cwd: f.root})
	require.That(t, len(preview.Routes) > 0, "missing routes before client.enableFeatures")
	w.fails(proto.CodeBadRequest, proto.MethodSessionNew, proto.SessionNewParams{Cwd: f.root})
	w.call(proto.MethodSessionNew, proto.SessionNewParams{RouteID: preview.Routes[0].RouteID, CreationID: "v2-draft", Cwd: f.root}, nil)
	for _, method := range []string{"session.prompt", "session.setModel", "session.setThinking", "session.thinkingLevels", "plugins.setUsageSource"} {
		w.fails(proto.CodeUnknownMethod, method, nil)
	}
	var logicalID string
	eventually(t, func() bool {
		list := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{})
		for _, s := range list.Sessions {
			if s.NativeID == "v2-window" {
				logicalID = s.LogicalID
				return true
			}
		}
		return false
	})
	opened := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{LogicalID: logicalID})
	snap := callResult[proto.Snapshot](w, proto.MethodSessionSubscribe, proto.SessionRef{Session: opened.Session.Session})
	require.That(t, len(snap.Items) > 0 && snap.Items[0].DeferredBytes > 0, "unbounded default subscription")
	enabled := callResult[proto.ClientFeatures](w, proto.MethodClientEnableFeatures, proto.ClientFeatures{Features: []string{"future"}})
	require.That(t, enabled.Features != nil && len(enabled.Features) == 0, "client.enableFeatures must return features: []")
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, info.Features != nil && len(info.Features) == 0, "daemon.info must include features: []")
}
