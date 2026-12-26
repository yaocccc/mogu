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
	mkdir := func(name, scope string) trustDirectory {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(dir, 0700))
		d := bindTrustDirectory(dir)
		d.scope = scope
		return d
	}

	alphaWork := mkdir("work", "alpha")
	alphaChild := mkdir("work/child", "alpha")
	betaWork := bindTrustDirectory(alphaWork.path)
	betaWork.scope = "beta"
	betaOther := mkdir("work-2", "beta")

	// Missing config grants nothing.
	require.That(t, !alphaWork.trusted(state) && !betaWork.trusted(state), "missing config granted trust")

	// 1. Global trustAll has highest precedence: covers ALL opted-in backends
	//    even when backendTrust explicitly sets trustAll: false and even without a pinned path.
	set(`{"trustAll":true,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":false,"trustedDirectories":[]},"beta":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, alphaWork.trusted(state) && alphaChild.trusted(state) && betaWork.trusted(state) && betaOther.trusted(state), "global trustAll did not override backend config")
	require.That(t, (trustDirectory{}).trustedFor(state, "alpha") && (trustDirectory{}).trustedFor(state, "beta"), "global trustAll ignored unpinned dir")
	require.That(t, !(trustDirectory{}).trustedFor(state, ""), "empty scope must never match")

	// 2. Global trustedDirectories applies to ALL opted-in backends for exact canonical paths only.
	set(`{"trustAll":false,"trustedDirectories":["` + alphaWork.path + `"],"backendTrust":{"alpha":{"trustAll":false},"beta":{"trustAll":false}}}`)
	require.That(t, alphaWork.trusted(state) && betaWork.trusted(state), "global trustedDirectories did not cover all backends")
	require.That(t, !alphaChild.trusted(state) && !betaOther.trusted(state), "global trustedDirectories leaked to child or other dir")
	link := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(alphaWork.path, link))
	require.That(t, bindTrustDirectory(link).path == "", "symlink bound as canonical trust directory")

	// 3. Backend-level backendTrust.<scope>.trustAll applies ONLY to that scope (even unpinned).
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":true,"trustedDirectories":[]},"beta":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, alphaWork.trusted(state) && alphaChild.trusted(state) && (trustDirectory{}).trustedFor(state, "alpha"), "backend trustAll ignored")
	require.That(t, !betaWork.trusted(state) && !betaOther.trusted(state) && !(trustDirectory{}).trustedFor(state, "beta"), "other backend inherited alpha trustAll")

	// 4. Backend-level backendTrust.<scope>.trustedDirectories applies ONLY to that scope and exact dir.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustedDirectories":["` + alphaWork.path + `"]},"beta":{"trustedDirectories":["` + betaOther.path + `"]}}}`)
	require.That(t, alphaWork.trusted(state) && !alphaChild.trusted(state), "alpha backend dir trust broken")
	require.That(t, !betaWork.trusted(state) && betaOther.trusted(state), "beta backend dir trust broken")

	// Replaced directory invalidates live writer's pinned trustDirectory.
	replaced := mkdir("ephemeral", "alpha")
	set(`{"trustedDirectories":["` + replaced.path + `"]}`)
	require.That(t, replaced.trusted(state), "fresh dir not trusted")
	require.NoError(t, os.Rename(replaced.path, replaced.path+".old"))
	require.NoError(t, os.Mkdir(replaced.path, 0700))
	require.That(t, !replaced.current() && !replaced.trusted(state), "replacement inherited live writer directory trust")

	// Disabling all config switches restores manual approval immediately.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"alpha":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, !alphaWork.trusted(state) && !betaOther.trusted(state), "revoked grant reused")

	// Invalid or unsafe configs must fail closed.
	for _, raw := range []string{
		`{"truſtAll":true,"trustAll":false}`, `{"trustAll":false,"truſtAll":true}`,
		`{"trustAll":true,"TrustAll":false}`, `{"trustAll":true,"unknown":1}`,
		`{"trustAll":"true"}`, `{"trustAll":true,"trustedDirectories":["relative"]}`,
		`{"trustedDirectories":["/a/../b"]}`, `{"trustedDirectories":null}`, `{"trustAll":true}{}`,
		`{"backendTrust":null}`,
		`{"backendTrust":{"alpha":null}}`,
		`{"backendTrust":{"ALPHA":{"trustAll":true}}}`,
		`{"backendTrust":{"alpha":{"unknown":true}}}`,
		`{"backendTrust":{"alpha":{"trustedDirectories":["relative"]}}}`,
		`{"backendTrust":{"alpha":{"trustedDirectories":null}}}`,
		`{"backendTrust":{"alpha":{"trustAll":true},"ALPHA":{"trustAll":false}}}`,
	} {
		set(raw)
		require.That(t, !alphaWork.trusted(state) && !(trustDirectory{}).trustedFor(state, "alpha"), raw)
	}
	set(`{"trustAll":true}`)
	require.NoError(t, os.Chmod(path, 0666))
	require.That(t, !alphaWork.trusted(state), "unsafe config accepted")
}

func TestServerSessionTrustMemory(t *testing.T) {
	var nilServer *Server
	require.That(t, !nilServer.sessionTrusted("s1"))
	nilServer.trustSession("s1")
	nilServer.forgetSessionTrust("s1")

	s := &Server{}
	require.That(t, !s.sessionTrusted("") && !s.sessionTrusted("s1"))
	s.trustSession("")
	require.That(t, !s.sessionTrusted(""))
	s.trustSession("s1")
	require.That(t, s.sessionTrusted("s1") && !s.sessionTrusted("s2"))
	s.forgetSessionTrust("s1")
	require.That(t, !s.sessionTrusted("s1"))
}
