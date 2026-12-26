//go:build linux

package daemon

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustConfig(t *testing.T) {
	t.Parallel()
	state, root := t.TempDir(), t.TempDir()
	path := filepath.Join(state, proto.DaemonConfigFile)
	set := func(data string) {
		t.Helper()
		require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	}
	mkdir := func(name string) trustDirectory {
		t.Helper()
		dir := filepath.Join(root, name)
		require.NoError(t, os.Mkdir(dir, 0700))
		return bindTrustDirectory(dir)
	}
	a, b, child := mkdir("work"), mkdir("work-2"), mkdir("work/child")
	require.That(t, !a.trusted(state), "missing config granted trust")
	set(`{"backends":[],"listen":"127.0.0.1:8765","trustAll":false,"TrustedDirectories":[]}`)
	errs := make(chan error, 3)
	for _, d := range []trustDirectory{a, b, a} {
		go func() { errs <- d.save(state) }()
	}
	for range 3 {
		require.NoError(t, <-errs)
	}
	cfg, err := LoadConfig(state)
	require.NoError(t, err)
	require.That(t, !cfg.TrustAll && cfg.Backends != nil && len(cfg.Backends) == 0 && len(cfg.TrustedDirectories) == 2 && slices.Equal([]string(cfg.Listen), []string{"127.0.0.1:8765"}), cfg)
	require.That(t, a.trusted(state) && b.trusted(state) && !child.trusted(state) && !bindTrustDirectory(root).trusted(state), cfg)
	require.NoError(t, os.Rename(a.path, a.path+".old"))
	mkdir("work")
	require.That(t, !a.current() && !a.trusted(state) && a.save(state) != nil, "replacement inherited live writer")
	link := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(b.path, link))
	require.That(t, bindTrustDirectory(link).path == "", "symlink offered")
	set(`{"trustAll":true,"unknown":1,"defaultBackend":"codex"}`)
	require.That(t, child.trusted(state) && b.trusted(state), "global switch with unknown fields ignored")
	set(`{"trustedDirectories":[],"defaultBackend":"codex"}`)
	require.NoError(t, b.save(state))
	saved, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, b.trusted(state) && strings.Contains(string(saved), `"defaultBackend": "codex"`), string(saved))
	set(`{}`)
	require.That(t, !b.trusted(state), "revoked grant reused")
	for _, raw := range []string{
		`{"truſtAll":true,"trustAll":false}`, `{"trustAll":false,"truſtAll":true}`,
		`{"trustAll":true,"TrustAll":false}`,
		`{"trustAll":"true"}`, `{"trustAll":true,"trustedDirectories":["relative"]}`,
		`{"trustedDirectories":["/a/../b"]}`, `{"trustedDirectories":null}`, `{"trustAll":true}{}`,
	} {
		set(raw)
		require.That(t, !b.trusted(state) && b.save(state) != nil, raw)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.That(t, string(got) == raw, "invalid configuration overwritten")
	}
	set(`{"trustAll":true}`)
	require.NoError(t, os.Chmod(path, 0666))
	require.That(t, !b.trusted(state) && b.save(state) != nil, "unsafe config accepted")
}

func TestScopedDirectoryTrustConfig(t *testing.T) {
	t.Parallel()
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
	topWork := mkdir("work", "")
	scopedWork := mkdir("work", "demo")
	scopedWork2 := mkdir("work-2", "demo")
	otherScope := mkdir("work", "other")

	// Top-level trustAll + trustedDirectories must NEVER grant scoped trust.
	set(`{"trustAll":true,"trustedDirectories":["` + topWork.path + `"],"backendTrust":{"other":{"trustAll":true}}}`)
	require.That(t, topWork.trusted(state), "top-level trust broken")
	require.That(t, otherScope.trusted(state), "other scoped trust broken")
	require.That(t, !scopedWork.trusted(state), "scoped backend inherited top-level trust")
	require.That(t, !(trustDirectory{}).trustedFor(state, "demo"), "unpinned scoped dir inherited top-level trustAll")

	// Concurrent scoped saves must preserve top-level fields and other scopes.
	errs := make(chan error, 3)
	for _, d := range []trustDirectory{scopedWork, scopedWork2, scopedWork} {
		go func() { errs <- d.save(state) }()
	}
	for range 3 {
		require.NoError(t, <-errs)
	}
	cfg, err := LoadConfig(state)
	require.NoError(t, err)
	require.That(t, cfg.TrustAll && slices.Equal(cfg.TrustedDirectories, []string{topWork.path}), cfg)
	require.That(t, cfg.BackendTrust["other"].TrustAll, cfg.BackendTrust)
	require.That(t, !cfg.BackendTrust["demo"].TrustAll && len(cfg.BackendTrust["demo"].TrustedDirectories) == 2, cfg.BackendTrust["demo"])
	require.That(t, scopedWork.trusted(state) && scopedWork2.trusted(state), "scoped saves did not activate")

	// Scoped trustAll works without a pinned path and stays isolated from top-level.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"demo":{"trustAll":true,"trustedDirectories":["` + scopedWork.path + `"]}}}`)
	require.That(t, !topWork.trusted(state), "top-level inherited scoped trust")
	require.That(t, (trustDirectory{}).trustedFor(state, "demo"), "scoped trustAll ignored unpinned dir")
	// Removing directory while scoped trustAll is true still leaves global trust active.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"demo":{"trustAll":true,"trustedDirectories":[]}}}`)
	require.That(t, scopedWork.trusted(state), "scoped trustAll should override empty dir list")
	// Disabling both restores manual approval immediately.
	set(`{"trustAll":false,"trustedDirectories":[],"backendTrust":{"demo":{"trustAll":false,"trustedDirectories":[]}}}`)
	require.That(t, !scopedWork.trusted(state), "scoped trust survived revocation")

	// Unknown keys inside backendTrust or at top level are ignored (and do not grant trust).
	set(`{"backendTrust":{"demo":{"unknown":true}},"defaultBackend":"codex"}`)
	require.That(t, !scopedWork.trusted(state), "unknown scoped key granted trust")
	require.NoError(t, scopedWork.save(state))
	savedScoped, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, scopedWork.trusted(state) && strings.Contains(string(savedScoped), `"defaultBackend": "codex"`), string(savedScoped))

	// Invalid backendTrust shapes must fail closed without overwriting config.
	for _, raw := range []string{
		`{"backendTrust":null}`,
		`{"backendTrust":{"demo":null}}`,
		`{"backendTrust":{"DEMO":{"trustAll":true}}}`,
		`{"backendTrust":{"demo":{"trustedDirectories":["relative"]}}}`,
		`{"backendTrust":{"demo":{"trustedDirectories":null}}}`,
		`{"backendTrust":{"demo":{"trustAll":true},"DEMO":{"trustAll":false}}}`,
	} {
		set(raw)
		require.That(t, !scopedWork.trusted(state) && scopedWork.save(state) != nil, raw)
		got, err := os.ReadFile(path)
		require.NoError(t, err)
		require.That(t, string(got) == raw, "invalid scoped config overwritten")
	}
}
