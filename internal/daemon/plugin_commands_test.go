//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPluginForwardNativeWire(t *testing.T) {
	f := extensionFixture(t, "demo", []byte(`return {id="demo",description="Test",onLoad=function(m)
		m.command("go",function(c)
			if c.args=="" then c:forward_native() else c:notify("usage") end
		end)
	end}`))
	w := f.connect(t)
	run := func(args string) map[string]any {
		return callResult[map[string]any](w, proto.MethodPluginsRun, proto.PluginRunParams{Name: "demo.go", Args: args})
	}
	got := run("")
	require.That(t, len(got) == 1 && got["forwardNative"] == true, got)
	got = run("invalid")
	require.That(t, len(got) == 1 && got["notify"] == "usage", got)
}
