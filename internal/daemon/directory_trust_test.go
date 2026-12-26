//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestTieredTrustConfig(t *testing.T) {
	state, root := t.TempDir(), t.TempDir()
	path := filepath.Join(state, proto.DaemonConfigFile)
	set := func(data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	mkdir := func(name string) trustDirectory {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(dir, 0700))
		return bindTrustDirectory(dir)
	}

	work := mkdir("work")
	child := mkdir("work/child")
	other := mkdir("work-2")

	// Missing config grants nothing.
	require.That(t, !work.trustedFor(state, "alpha") && !work.trustedFor(state, "beta"), "missing config granted trust")

	// 1. Global trustAll has highest precedence: covers ALL opted-in backends
	//    even when backendTrust explicitly sets trustAll: false and even without a pinned path.
	set(`{"trustAll":true,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":false,"trustedDirectories":[]},"beta":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, work.trustedFor(state, "alpha") && child.trustedFor(state, "alpha") && work.trustedFor(state, "beta") && other.trustedFor(state, "beta"), "global trustAll did not override backend config")
	require.That(t, (trustDirectory{}).trustedFor(state, "alpha") && (trustDirectory{}).trustedFor(state, "beta"), "global trustAll ignored unpinned dir")
	require.That(t, !(trustDirectory{}).trustedFor(state, ""), "empty scope must never match")

	// 2. Global trustedDirectories applies to ALL opted-in backends for exact canonical paths only.
	set(`{"trustAll":false,"trustedDirectories":["` + work.path + `"],"backendTrust":{"alpha":{"trustAll":false},"beta":{"trustAll":false}}}`)
	require.That(t, work.trustedFor(state, "alpha") && work.trustedFor(state, "beta"), "global trustedDirectories did not cover all backends")
	require.That(t, !child.trustedFor(state, "alpha") && !other.trustedFor(state, "beta"), "global trustedDirectories leaked to child or other dir")
	link := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(work.path, link))
	require.That(t, bindTrustDirectory(link).path == "", "symlink bound as canonical trust directory")

	// 3. Backend-level backendTrust.<scope>.trustAll applies ONLY to that scope (even unpinned).
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":true,"trustedDirectories":[]},"beta":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, work.trustedFor(state, "alpha") && child.trustedFor(state, "alpha") && (trustDirectory{}).trustedFor(state, "alpha"), "backend trustAll ignored")
	require.That(t, !work.trustedFor(state, "beta") && !other.trustedFor(state, "beta") && !(trustDirectory{}).trustedFor(state, "beta"), "other backend inherited alpha trustAll")

	// 4. Backend-level backendTrust.<scope>.trustedDirectories applies ONLY to that scope and exact dir.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustedDirectories":["` + work.path + `"]},"beta":{"trustedDirectories":["` + other.path + `"]}}}`)
	require.That(t, work.trustedFor(state, "alpha") && !child.trustedFor(state, "alpha"), "alpha backend dir trust broken")
	require.That(t, !work.trustedFor(state, "beta") && other.trustedFor(state, "beta"), "beta backend dir trust broken")

	// Replaced directory invalidates live writer's pinned trustDirectory.
	replaced := mkdir("ephemeral")
	set(`{"trustedDirectories":["` + replaced.path + `"]}`)
	require.That(t, replaced.trustedFor(state, "alpha"), "fresh dir not trusted")
	require.NoError(t, os.Rename(replaced.path, replaced.path+".old"))
	require.NoError(t, os.Mkdir(replaced.path, 0700))
	require.That(t, !replaced.current() && !replaced.trustedFor(state, "alpha"), "replacement inherited live writer directory trust")

	// Disabling all config switches restores manual approval immediately.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, !work.trustedFor(state, "alpha") && !other.trustedFor(state, "beta"), "revoked grant reused")

	// Unknown fields neither invalidate known grants nor grant trust by themselves.
	set(`{"trustAll":true,"unknown":1,"defaultBackend":"codex"}`)
	require.That(t, child.trustedFor(state, "alpha") && other.trustedFor(state, "beta"), "global switch with unknown fields ignored")
	set(`{"backendTrust":{"alpha":{"unknown":true}},"defaultBackend":"codex"}`)
	_, err := LoadConfig(state)
	require.NoError(t, err)
	require.That(t, !work.trustedFor(state, "alpha"), "unknown scoped key granted trust")

	// Invalid or unsafe configs must fail closed.
	for _, raw := range []string{
		`{"truſtAll":true,"trustAll":false}`, `{"trustAll":false,"truſtAll":true}`,
		`{"trustAll":true,"TrustAll":false}`,
		`{"trustAll":"true"}`, `{"trustAll":true,"trustedDirectories":["relative"]}`,
		`{"trustedDirectories":["/a/../b"]}`, `{"trustedDirectories":null}`, `{"trustAll":true}{}`,
		`{"backendTrust":null}`,
		`{"backendTrust":{"alpha":null}}`,
		`{"backendTrust":{"ALPHA":{"trustAll":true}}}`,
		`{"backendTrust":{"alpha":{"truſtAll":true,"trustAll":false}}}`,
		`{"backendTrust":{"alpha":{"trustAll":false,"truſtAll":true}}}`,
		`{"backendTrust":{"alpha":{"trustedDirectories":["relative"]}}}`,
		`{"backendTrust":{"alpha":{"trustedDirectories":null}}}`,
		`{"backendTrust":{"alpha":{"trustAll":true},"ALPHA":{"trustAll":false}}}`,
	} {
		set(raw)
		_, err := LoadConfig(state)
		require.That(t, err != nil, raw)
		require.That(t, !work.trustedFor(state, "alpha") && !(trustDirectory{}).trustedFor(state, "alpha"), raw)
	}
	set(`{"trustAll":true}`)
	require.NoError(t, os.Chmod(path, 0666))
	require.That(t, !work.trustedFor(state, "alpha"), "unsafe config accepted")
}
