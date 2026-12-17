package toolview_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiUsageRevision(t *testing.T) {
	revision := func(views ...*toolview.Template) string {
		return toolview.New(views...).PiUsageRevision()
	}
	const run = `{"driver":["pi"],"tool":"run","card":{"title":"Run"},
		"when":{"path":"details.ready","eq":true},
		"usage":{"each":"details.jobs","index":".id",
		"final":{"when":{"path":".ok","eq":true},"usage":[".stats",".fallback"]}}}`
	base := compile(t, "alpha", run)
	other := compile(t, "beta", strings.Replace(run, `"run"`, `"other"`, 1))
	codex := compile(t, "alpha", strings.Replace(run, `"pi"`, `"codex"`, 1))
	shadowed := compile(t, "beta", strings.Replace(run, ".stats", ".extra", 1))
	card := compile(t, "card", `{"driver":["pi"],"tool":"show","card":{"title":"Show"}}`)
	legacy := (*toolview.Registry)(nil).PiUsageRevision()
	require.That(t, revision(card, codex) == legacy, "unrelated views changed legacy receipts")

	want := revision(base, other)
	same := compile(t, "alpha", strings.NewReplacer(
		`"title":"Run"`, `"title":"Updated"`,
		`"each":"details.jobs","index":".id"`, `"index":".id", "each":"details.jobs"`,
	).Replace(run))
	require.That(t, want != legacy && revision(other, shadowed, card, codex, same) == want, "irrelevant reload changed revision")
	require.That(t, revision(other, shadowed) != want, "changed winner ignored")
	require.That(t, revision(base) != want, "removed rule ignored")
	for _, change := range [][2]string{
		{"details.ready", "details.done"},
		{".ok", ".complete"},
		{`".stats",".fallback"`, `".fallback",".stats"`},
		{`"run"`, `"renamed"`},
	} {
		updated := compile(t, "alpha", strings.Replace(run, change[0], change[1], 1))
		require.That(t, revision(updated, other) != want, change)
	}
}
