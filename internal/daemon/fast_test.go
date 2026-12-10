//go:build linux

package daemon_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Codex Fast mode (pi-goui hostui instance_mode.go): one desired level per
// daemon, restored on each writer, saved by one writer.

func codexPi(t *testing.T) string {
	t.Helper()
	bin, err := filepath.Abs("../../tests/fake_daemon_codex.py")
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func setupCodex(t *testing.T, cfg map[string]any) fixture {
	t.Helper()
	f := setupPi(t, 0, codexPi(t))
	f.codex(t, cfg)
	return f
}

// restart replaces the server with a new one on the same directories.
func (f fixture) restart(t *testing.T) fixture {
	t.Helper()
	f.s.Close()
	s, err := daemon.New(daemon.Config{Token: "secret", Cwd: f.root, AgentDir: f.agent, Pi: codexPi(t)})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.LocalHandler())
	t.Cleanup(func() { s.Close(); srv.Close() })
	f.s, f.url = s, "ws"+strings.TrimPrefix(srv.URL, "http")+proto.WSPath
	return f
}

func (f fixture) codex(t *testing.T, cfg map[string]any) {
	t.Helper()
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(f.root, "codex.tmp")
	if err = os.WriteFile(tmp, b, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(tmp, filepath.Join(f.root, "codex.json")); err != nil {
		t.Fatal(err)
	}
}

type codexCall struct {
	PID           int
	Method, Level string
}

// codexCalls lists the capability calls of the Pi behind session i (all Pis
// when i is empty).
func codexCalls(t *testing.T, f fixture, i proto.SessionInfo) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "codex-calls.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for line := range strings.SplitSeq(strings.TrimSpace(string(raw)), "\n") {
		var c codexCall
		if err = json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		// The proxy's pid is not Pi's; match by the order of starts instead.
		if i.Session == "" || c.PID == proxyPID(t, f, i) {
			out = append(out, strings.TrimPrefix(c.Method, "codex-fast.")+" "+c.Level)
		}
	}
	return out
}

// proxyPID finds the proxy that runs the fake Pi of session i.
func proxyPID(t *testing.T, f fixture, i proto.SessionInfo) int {
	t.Helper()
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pidOf(t, i)))
	if err != nil {
		t.Fatal(err)
	}
	// pid (comm) state ppid ...
	fields := strings.Fields(string(raw[strings.LastIndexByte(string(raw), ')')+1:]))
	var ppid int
	fmt.Sscan(fields[1], &ppid)
	return ppid
}

func savedLevel(t *testing.T, f fixture) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.agent, "codex-fast.json"))
	if os.IsNotExist(err) {
		return ""
	}
	var v struct{ Level string }
	if err != nil || json.Unmarshal(raw, &v) != nil {
		t.Fatalf("codex-fast.json: %v %s", err, raw)
	}
	return v.Level
}

func (w *wire) fastState() proto.FastState {
	w.t.Helper()
	var st proto.FastState
	w.call(proto.MethodFastGet, nil, &st)
	return st
}

func (w *wire) fastChanged(level string) {
	w.t.Helper()
	for {
		for _, e := range w.events {
			var st proto.FastState
			if e.Event == proto.EventFastChanged && json.Unmarshal(e.Data, &st) == nil && st.Level == level {
				return
			}
		}
		w.read()
	}
}

func fastIs(level string) func(proto.Snapshot) bool {
	return func(s proto.Snapshot) bool { return s.Meta.Fast == level }
}

func TestFastStartupDefaultAndSharedLevel(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"fast": true}) // legacy flag
	f = f.restart(t)                                                                      // read at daemon start
	a, b := f.connect(t), f.connect(t)
	if st := b.fastState(); st.Level != "fast" || !slices.Equal(st.Levels, []string{"normal", "fast", "ultrafast"}) {
		t.Fatalf("startup default: %+v", st)
	}
	i, j := a.create(), a.create()
	for _, s := range []proto.SessionInfo{i, j} {
		a.until(s.Session, 2*time.Second, fastIs("fast"))
		// A saved default is restored in memory, never written again.
		if calls := codexCalls(t, f, s); !slices.Equal(calls, []string{"get ", "apply fast"}) {
			t.Fatalf("start calls: %v", calls)
		}
	}
	var st proto.FastState
	a.call(proto.MethodFastSet, proto.FastSetParams{Level: "ultrafast"}, &st)
	if st.Level != "ultrafast" || savedLevel(t, f) != "ultrafast" {
		t.Fatalf("set: %+v file %q", st, savedLevel(t, f))
	}
	b.fastChanged("ultrafast")
	for _, s := range []proto.SessionInfo{i, j} {
		b.until(s.Session, 2*time.Second, fastIs("ultrafast"))
	}
	// One writer saves, the other restores the level in memory only.
	all := append(codexCalls(t, f, i), codexCalls(t, f, j)...)
	if n := slices.Index(all, "set ultrafast"); n < 0 || slices.Contains(all[n+1:], "set ultrafast") || !slices.Contains(all, "apply ultrafast") {
		t.Fatalf("set/apply split: %v", all)
	}
	a.fails(proto.CodeBadRequest, proto.MethodFastSet, proto.FastSetParams{Level: "warp"})
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
}

// pi-goui choose: without a writer the level only changes in memory; the
// next writer saves it, later ones restore it.
func TestFastChosenWithoutWriterIsSavedByNextWriter(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	a, b := f.connect(t), f.connect(t)
	b.call(proto.MethodDaemonInfo, nil, nil)
	var st proto.FastState
	a.call(proto.MethodFastSet, proto.FastSetParams{Level: "fast"}, &st)
	if st.Level != "fast" || savedLevel(t, f) != "" {
		t.Fatalf("choose: %+v file %q", st, savedLevel(t, f))
	}
	b.fastChanged("fast")
	if _, err := os.Stat(filepath.Join(f.root, "wire.jsonl")); !os.IsNotExist(err) {
		t.Fatal("choosing a mode started Pi")
	}
	i := a.create()
	a.until(i.Session, 2*time.Second, fastIs("fast"))
	if calls := codexCalls(t, f, i); !slices.Equal(calls, []string{"get ", "set fast"}) || savedLevel(t, f) != "fast" {
		t.Fatalf("first writer: %v file %q", calls, savedLevel(t, f))
	}
	j := a.create()
	a.until(j.Session, 2*time.Second, fastIs("fast"))
	if calls := codexCalls(t, f, j); !slices.Equal(calls, []string{"get ", "apply fast"}) {
		t.Fatalf("second writer saved again: %v", calls)
	}
}

// A Pi without the capability runs normally and shows no mode.
func TestFastCapabilityMissingOrAbsent(t *testing.T) {
	for _, mode := range []string{"missing", "absent"} {
		t.Run(mode, func(t *testing.T) {
			f := setupCodex(t, map[string]any{"mode": mode})
			a := f.connect(t)
			i := a.create()
			if s := a.snapshot(i.Session); s.Meta.Fast != "" || s.Meta.Error != "" {
				t.Fatalf("meta: %+v", s.Meta)
			}
			a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
			// No writer can save it: the level is only chosen.
			var st proto.FastState
			a.call(proto.MethodFastSet, proto.FastSetParams{Level: "ultrafast"}, &st)
			if st.Level != "ultrafast" || savedLevel(t, f) != "" {
				t.Fatalf("set: %+v", st)
			}
			want := []string{"get "}
			if mode == "absent" {
				want = nil
			}
			if calls := codexCalls(t, f, i); !slices.Equal(calls, want) {
				t.Fatalf("calls on a writer without the capability: %v", calls)
			}
		})
	}
}

func promptSent(t *testing.T, f fixture, text string) bool {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(raw), `"message": "`+text+`"`)
}

// A capability that cannot restore the level (older codex-fast without apply)
// keeps the writer usable but never sends a prompt at a stale level; the
// preparation is retried before each prompt.
func TestFastRestoreFailureBlocksPromptsOnly(t *testing.T) {
	f := setupCodex(t, map[string]any{"mode": "noapply"})
	a := f.connect(t)
	i := a.create()
	s := a.snapshot(i.Session)
	if s.Meta.Phase != proto.PhaseLive || s.Meta.Fast != "" {
		t.Fatalf("writer: %+v", s.Meta)
	}
	e := a.wait(a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "blocked"}), nil)
	if e == nil || e.Code != proto.CodeBackend || !strings.Contains(e.Message, "update codex-fast and pi-ui") || promptSent(t, f, "blocked") {
		t.Fatalf("prompt at a stale level: %+v", e)
	}
	a.call(proto.MethodSessionThinkingLevels, proto.SessionRef{Session: i.Session}, nil) // other commands work
	f.codex(t, map[string]any{"mode": "normal"})
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "retried"}, nil)
	if !promptSent(t, f, "retried") || a.snapshot(i.Session).Meta.Fast != "normal" {
		t.Fatal("preparation not retried before the prompt")
	}
}

// A failed save does not block the writer: it runs at the chosen level and
// the next writer tries to save again (pi-goui Prepare).
func TestFastFailedSaveLeavesItToNextWriter(t *testing.T) {
	f := setupCodex(t, map[string]any{"mode": "readonly"})
	a := f.connect(t)
	a.call(proto.MethodFastSet, proto.FastSetParams{Level: "fast"}, nil)
	i := a.create()
	a.until(i.Session, 2*time.Second, fastIs("fast"))
	if calls := codexCalls(t, f, i); !slices.Equal(calls, []string{"get ", "set fast", "apply fast"}) || savedLevel(t, f) != "" {
		t.Fatalf("failed save: %v", calls)
	}
	f.codex(t, map[string]any{"mode": "normal"})
	j := a.create()
	if calls := codexCalls(t, f, j); !slices.Equal(calls, []string{"get ", "set fast"}) || savedLevel(t, f) != "fast" {
		t.Fatalf("next writer: %v", calls)
	}
	// An explicit save that the capability rejects is reported, not chosen.
	f.codex(t, map[string]any{"mode": "readonly"})
	e := a.wait(a.send(proto.MethodFastSet, proto.FastSetParams{Level: "ultrafast"}), nil)
	if e == nil || e.Code != proto.CodeBackend || !strings.Contains(e.Message, "Save Codex mode failed") || a.fastState().Level != "fast" {
		t.Fatalf("rejected save: %+v", e)
	}
}

// A save whose outcome is unknown is never sent again automatically.
func TestFastUnknownSaveNotRetried(t *testing.T) {
	defer daemon.SetFastTimeout(300 * time.Millisecond)()
	f := setupCodex(t, map[string]any{"hang": []string{"codex-fast.set"}})
	a := f.connect(t)
	a.call(proto.MethodFastSet, proto.FastSetParams{Level: "fast"}, nil)
	i := a.create()
	a.until(i.Session, 2*time.Second, fastIs("fast"))
	j := a.create()
	a.until(j.Session, 2*time.Second, fastIs("fast"))
	all := append(codexCalls(t, f, i), codexCalls(t, f, j)...)
	n := 0
	for _, c := range all {
		if c == "set fast" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("save repeated: %v", all)
	}
	e := a.wait(a.send(proto.MethodFastSet, proto.FastSetParams{Level: "normal"}), nil)
	if e == nil || e.Code != proto.CodeUnknown {
		t.Fatalf("unknown outcome reported as %+v", e)
	}
}

// codex.settings-saved (e.g. /codex-fast inside one Pi) becomes the daemon's
// level and the other writers restore it.
func TestFastSavedFactSharedWithOtherWriters(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	a := f.connect(t)
	i, j := a.create(), a.create()
	a.until(j.Session, 2*time.Second, fastIs("normal"))
	control, err := os.OpenFile(filepath.Join(f.root, fmt.Sprintf("control-%d.jsonl", pidOf(t, i))), os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fact, _ := json.Marshal(map[string]any{"name": "codex.settings-saved", "data": map[string]string{"level": "ultrafast"}})
	line, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "method": "notify", "message": "pi-goui:event:v1:" + string(fact)})
	fmt.Fprintln(control, string(line))
	control.Close()
	a.fastChanged("ultrafast")
	a.until(j.Session, 2*time.Second, fastIs("ultrafast"))
	if calls := codexCalls(t, f, j); !slices.Contains(calls, "apply ultrafast") || slices.Contains(calls, "set ultrafast") {
		t.Fatalf("other writer: %v", calls)
	}
}

// An unreadable startup default never invents a level; fixing it recovers.
func TestFastUnknownStartupDefault(t *testing.T) {
	f := setupCodex(t, map[string]any{})
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"level": "future"})
	f = f.restart(t)
	a := f.connect(t)
	if st := a.fastState(); st.Level != "" || len(st.Levels) != 0 {
		t.Fatalf("invented: %+v", st)
	}
	a.fails(proto.CodeBackend, proto.MethodFastSet, proto.FastSetParams{Level: "fast"})
	i := a.create()
	e := a.wait(a.send(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "blocked"}), nil)
	if e == nil || !strings.Contains(e.Message, "startup default") {
		t.Fatalf("unknown default accepted: %+v", e)
	}
	writeJSON(t, filepath.Join(f.agent, "codex-fast.json"), map[string]any{"level": "fast"})
	a.call(proto.MethodSessionPrompt, proto.PromptParams{Session: i.Session, Text: "fixture"}, nil)
	if a.fastState().Level != "fast" || a.snapshot(i.Session).Meta.Fast != "fast" {
		t.Fatal("fixed default not adopted")
	}
}

// session.models also reports the enabledModels subset (pi-goui default list).
func TestSessionModelsScoped(t *testing.T) {
	f := setup(t, 0)
	a := f.connect(t)
	i := a.create()
	var m proto.ModelsResult
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &m)
	if len(m.Models) != 2 || m.Scoped != nil {
		t.Fatalf("unscoped: %+v", m)
	}
	writeJSON(t, filepath.Join(f.agent, "settings.json"), map[string]any{"enabledModels": []string{"test/*second:high"}})
	a.call(proto.MethodSessionModels, proto.SessionRef{Session: i.Session}, &m)
	if len(m.Models) != 2 || len(m.Scoped) != 1 || m.Scoped[0] != (view.ModelInfo{ID: "fixture-second", Name: "fixture-second", Provider: "test", ContextWindow: 200000}) {
		t.Fatalf("scoped: %+v", m)
	}
}

func countCalls(calls []string, call string) int {
	n := 0
	for _, c := range calls {
		if c == call {
			n++
		}
	}
	return n
}

// Two clients set the level at once while the first save is in flight: one
// save reaches the disk, the other request fails with busy, and the daemon,
// the file, the live writer and a restarted daemon all agree.
func TestFastConcurrentSetsSaveOneAtATime(t *testing.T) {
	f := setupCodex(t, map[string]any{"slow": []string{"codex-fast.set"}})
	a, b := f.connect(t), f.connect(t)
	i := a.create()
	a.until(i.Session, 2*time.Second, fastIs("normal"))
	ida := a.send(proto.MethodFastSet, proto.FastSetParams{Level: "fast"})
	idb := b.send(proto.MethodFastSet, proto.FastSetParams{Level: "ultrafast"})
	var sa, sb proto.FastState
	ea, eb := a.wait(ida, &sa), b.wait(idb, &sb)
	var won string
	switch {
	case ea == nil && eb != nil && eb.Code == proto.CodeBusy && sa.Level == "fast":
		won = "fast"
	case eb == nil && ea != nil && ea.Code == proto.CodeBusy && sb.Level == "ultrafast":
		won = "ultrafast"
	default:
		t.Fatalf("a %+v %+v, b %+v %+v", sa, ea, sb, eb)
	}
	all := codexCalls(t, f, proto.SessionInfo{})
	if countCalls(all, "set fast")+countCalls(all, "set ultrafast") != 1 || savedLevel(t, f) != won {
		t.Fatalf("saves %v file %q, want one save of %s", all, savedLevel(t, f), won)
	}
	if st := b.fastState(); st.Level != won {
		t.Fatalf("daemon level %+v, want %s", st, won)
	}
	a.until(i.Session, 2*time.Second, fastIs(won))
	// The slot is free again: a later change goes through.
	var st proto.FastState
	b.call(proto.MethodFastSet, proto.FastSetParams{Level: "normal"}, &st)
	if st.Level != "normal" || savedLevel(t, f) != "normal" {
		t.Fatalf("later set: %+v file %q", st, savedLevel(t, f))
	}
	a.until(i.Session, 2*time.Second, fastIs("normal"))
	f = f.restart(t)
	if st := f.connect(t).fastState(); st.Level != "normal" {
		t.Fatalf("restart read %+v", st)
	}
}

// A level chosen without a writer is saved by exactly one of several writers
// that start together; the others only restore it, and a fast.set meanwhile
// reports busy instead of racing the save.
func TestFastPendingLevelSavedOnceByConcurrentWriters(t *testing.T) {
	f := setupCodex(t, map[string]any{"slow": []string{"codex-fast.set"}, "slowSeconds": 1})
	a, b := f.connect(t), f.connect(t)
	a.call(proto.MethodFastSet, proto.FastSetParams{Level: "fast"}, nil) // no writer: chosen only
	na := a.send(proto.MethodSessionNew, proto.SessionNewParams{})
	nb := b.send(proto.MethodSessionNew, proto.SessionNewParams{})
	var oa, ob proto.SessionOpened
	if e := a.wait(na, &oa); e != nil {
		t.Fatal(e)
	}
	if e := b.wait(nb, &ob); e != nil {
		t.Fatal(e)
	}
	a.until(oa.Session.Session, 3*time.Second, fastIs("fast"))
	b.until(ob.Session.Session, 3*time.Second, fastIs("fast"))
	all := codexCalls(t, f, proto.SessionInfo{})
	if countCalls(all, "set fast") != 1 || countCalls(all, "apply fast") != 1 || savedLevel(t, f) != "fast" {
		t.Fatalf("calls %v file %q", all, savedLevel(t, f))
	}
	// Nothing is pending any more: a third writer only restores.
	j := a.create()
	a.until(j.Session, 2*time.Second, fastIs("fast"))
	if calls := codexCalls(t, f, j); !slices.Equal(calls, []string{"get ", "apply fast"}) {
		t.Fatalf("third writer: %v", calls)
	}
}
