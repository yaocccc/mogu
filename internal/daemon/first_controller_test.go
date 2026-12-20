//go:build linux

package daemon_test

import (
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestFirstPiController(t *testing.T) {
	p := piScenarioFixture(t, "Reopen", 0)
	require.That(t, p.path == "controller", "first writer", p.path)
	id, native, file := p.view.Meta.LogicalID, p.view.Meta.NativeID, p.view.Meta.File
	require.That(t, native != "" && file != "" && file == p.writerFile(), p.view.Meta)
	p.reopen()
	require.That(t, p.view.Meta.LogicalID == id && p.view.Meta.NativeID == native && p.view.Meta.File == file, p.view.Meta)
	for _, ref := range []proto.SessionOpenParams{{File: file}, {LogicalID: id}} {
		opened := callResult[proto.SessionOpened](p.w, proto.MethodSessionOpen, ref)
		require.That(t, opened.Session.Session == p.h && opened.Session.NativeID == native && opened.Session.File == file, opened)
	}
	require.That(t, len(p.journal("start")) == 2, "alias acquired a second writer")
}
