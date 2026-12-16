//go:build linux

package daemon_test

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestFSPreviewColdPi(t *testing.T) {
	f := setupWith(t, "", func(cfg *daemon.Config) { cfg.StateDir = filepath.Join(cfg.Cwd, "state") })
	w, other := f.connect(t), f.connect(t)
	info := callResult[proto.DaemonInfo](w, proto.MethodDaemonInfo, nil)
	require.That(t, slices.Contains(info.Features, "filePreviewV1"))
	i := saved(t, w)
	o := callResult[proto.SessionOpened](w, proto.MethodSessionOpen, proto.SessionOpenParams{File: i.File})
	s := w.snapshot(o.Session.Session)
	require.That(t, s.Meta.Phase == proto.PhaseCold && s.Meta.BindingEpoch == 0)
	const page = "<h1>private!</h1>"
	const name = "截图 & space.HTML"
	abs := filepath.Join(f.root, name)
	require.NoError(t, os.WriteFile(abs, []byte(page), 0600))
	v := proto.FSPreviewParams{Session: s.Meta.Session, BindingEpoch: &s.Meta.BindingEpoch, Path: abs}
	other.fails(proto.CodeNotFound, "fs.preview", v)
	w.fails(proto.CodeBadRequest, "fs.preview", map[string]any{"session": v.Session, "path": name})
	w.fails(proto.CodeBadRequest, "fs.preview", map[string]any{"cwd": f.root, "path": name, "bindingEpoch": 0})
	w.fails(proto.CodeBadRequest, "fs.preview", map[string]any{"session": v.Session, "path": 1, "bindingEpoch": 0})
	w.fails(proto.CodeNotFound, "fs.preview", map[string]any{"session": v.Session, "path": name, "bindingEpoch": 1})
	for _, path := range []string{abs, "./" + name} {
		v.Path = path
		r := callResult[map[string]string](w, "fs.preview", v)
		require.That(t, len(r) == 3 && r["path"] == name && r["mimeType"] == "text/html" && r["data"] == base64.StdEncoding.EncodeToString([]byte(page)))
	}
	for _, dir := range []string{f.agent, filepath.Join(f.root, "state")} {
		v.Path = filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(v.Path, []byte(page), 0600))
		w.fails(proto.CodeNotFound, "fs.preview", v)
	}
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "secret.svg"), []byte(page), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "large.html"), []byte(page), 0600))
	require.NoError(t, os.Truncate(filepath.Join(f.root, "large.html"), 1<<20+1))
	for _, tc := range []struct{ path, code, reason string }{
		{"secret.svg", proto.CodeUnavailable, "unsupported"},
		{"large.html", proto.CodeUnavailable, "too_large"},
		{"../secret.svg", proto.CodeNotFound, ""},
		{"missing-secret.svg", proto.CodeNotFound, ""},
		{"secret\n.html", proto.CodeNotFound, ""},
		{"secret\xff.html", proto.CodeNotFound, ""},
	} {
		v.Path = tc.path
		id := w.send("fs.preview", v)
		for w.replies[id].ID == 0 {
			w.read()
		}
		reply := w.replies[id]
		e := reply.Error
		require.That(t, len(reply.Result) == 0 && e != nil && e.Code == tc.code && e.Reason == tc.reason)
		require.That(t, !strings.Contains(e.Message, f.root) && !strings.Contains(e.Message, "secret") && !strings.Contains(e.Message, "private"))
	}
	v.Path = name
	other.snapshot(v.Session)
	w.call(proto.MethodSessionUnsubscribe, proto.SessionRef{Session: v.Session}, nil)
	w.fails(proto.CodeNotFound, "fs.preview", v)
	other.call(proto.MethodFSPreview, v, nil)
	require.That(t, starts(t, f.root) == 1 && len(liveList(other)) == 0)
}

func TestFSPreviewPiMembership(t *testing.T) {
	f, old, routed, i := workerReaders(t)
	m := routed.snapshot(i.Session).Meta
	old.snapshot(i.Session)
	v := proto.FSPreviewParams{Session: i.Session, BindingEpoch: &m.BindingEpoch, Path: "plot.svg"}
	require.NoError(t, os.WriteFile(filepath.Join(f.root, v.Path), []byte("<svg/>"), 0600))
	old.call(proto.MethodFSPreview, v, nil)
	routed.call(proto.MethodFSPreview, v, nil)

	// The subscription and epoch still match, but the Pi alias no longer does.
	index, err := catalog.Open(filepath.Join(f.root, "state"))
	require.NoError(t, err)
	defer index.Close()
	key := driver.NativeKey{Kind: "fake", Namespace: "other", ID: "x", Discriminator: "x"}
	require.NoError(t, index.Claim(t.Context(), i.LogicalID, "other", driver.Metadata{Key: key, CWD: f.root}))
	old.fails(proto.CodeNotFound, proto.MethodFSPreview, v)
	routed.fails(proto.CodeNotFound, proto.MethodFSPreview, v)
}

func TestFSPreviewCodexRouted(t *testing.T) {
	e := queueEdgeFixture(t)
	m := discoveredCodex(t, e)
	v := proto.FSPreviewParams{Session: m.Session, BindingEpoch: &m.BindingEpoch, Path: "plot.svg"}
	require.NoError(t, os.WriteFile(filepath.Join(e.root, v.Path), []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`), 0600))
	r := callResult[proto.FSPreviewResult](e.w, proto.MethodFSPreview, v)
	require.That(t, r.MIMEType == "image/svg+xml" && e.cxCount(t, "thread/resume") == 0 && e.cxCount(t, "turn/start") == 0)
	e.submit(m.Session, e.cx, "start", "activate writer", m.SelectionVersion, "accepted")
	e.await(t, "start", "completed")
	live := e.w.snapshot(m.Session).Meta
	require.That(t, live.BindingEpoch != m.BindingEpoch)
	e.w.fails(proto.CodeNotFound, proto.MethodFSPreview, v)
	v.BindingEpoch = &live.BindingEpoch
	require.That(t, callResult[proto.FSPreviewResult](e.w, proto.MethodFSPreview, v) == r)
	require.That(t, e.cxCount(t, "thread/resume") == 1 && e.cxCount(t, "turn/start") == 1)
}
