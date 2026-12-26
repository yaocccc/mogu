package toolview_test

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiUsageRevision(t *testing.T) {
	t.Parallel()
	revision := func(views ...*toolview.Template) string {
		return toolview.New(views...).UsageRevision("pi")
	}
	const run = `{"driver":["pi"],"tool":"run",
		"when":{"path":"details.ready","eq":true},
		"each":"details.jobs","index":".id",
		"final":{"when":{"path":".ok","eq":true},"usage":[".stats",".fallback"]}}`
	base := usage(t, "alpha", run)
	other := usage(t, "beta", strings.Replace(run, `"run"`, `"other"`, 1))
	codex := usage(t, "alpha", strings.Replace(run, `"pi"`, `"codex"`, 1))
	shadowed := usage(t, "beta", strings.Replace(run, ".stats", ".extra", 1))
	card := compile(t, "card", `{"driver":["pi"],"tool":"run","card":{"title":"Show"}}`)
	legacy := (*toolview.Registry)(nil).UsageRevision("pi")
	both := toolview.New(base, codex)
	require.That(t, both.UsageRevision("codex") != "" && both.UsageRevision("codex") != both.UsageRevision("pi"))
	require.That(t, both.UsageRevision("other") == "" && both.UsageRevision("") == "")
	require.That(t, revision(card, codex) == legacy, "unrelated views changed legacy receipts")

	want := revision(base, other)
	same := usage(t, "alpha", strings.NewReplacer(
		`["pi"]`, `["pi","codex"]`,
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
		updated := usage(t, "alpha", strings.Replace(run, change[0], change[1], 1))
		require.That(t, revision(updated, other) != want, change)
	}
}
