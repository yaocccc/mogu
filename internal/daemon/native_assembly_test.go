package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/activity"
	"github.com/yaocccc/mogu/internal/daemon/backend/pi/pirpc"
	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	pisession "github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/catalog"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/daemon/toolview"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func newNativePi(agentDir, bin string, args ...string) (*pi.Driver, error) {
	return pi.New(pi.Config{AgentDir: agentDir, Bin: bin, Args: args})
}

// Bind direct Pi readers through the same file identity and catalog lookup as
// an opened history, without starting a writer.
func bindTestPiHistory(t *testing.T, h *handle) {
	t.Helper()
	s := h.s
	if s.ctx == nil {
		s.ctx = t.Context()
	}
	d, err := newNativePi(t.TempDir(), "")
	require.NoError(t, err)
	s.backends, err = driver.NewRegistry(driver.Instance{ID: "instance", Kind: "pi", Driver: d, Health: driver.Ready, Capabilities: pi.Capabilities()})
	require.NoError(t, err)
	index, err := catalog.Open("", backend.IndexFormat())
	require.NoError(t, err)
	t.Cleanup(func() {
		h.ops.Wait()
		index.Close()
	})
	s.index = index
	if h.state.Cwd == "" {
		h.state.Cwd = t.TempDir()
	}
	if h.state.ID == "" {
		h.state.ID = "s"
	}
	h.file = filepath.Join(d.StorageRoot(), "sessions", "test.jsonl")
	h.state.File = h.file
	require.NoError(t, os.MkdirAll(filepath.Dir(h.file), 0700))
	header := marshal(map[string]string{"type": "session", "id": h.state.ID, "cwd": h.state.Cwd})
	require.NoError(t, os.WriteFile(h.file, append(header, '\n'), 0600))
	h.selected, err = os.Stat(h.file)
	require.NoError(t, err)
	row, _, err := s.fileMember(t.Context(), h.file, true)
	require.NoError(t, err)
	h.logicalID = row.ID
}

type observedPiProof struct {
	*pi.Driver
	acquired chan driver.IdleProof
}

func (d observedPiProof) AcquireIdle(ctx context.Context, k driver.NativeKey) (driver.IdleProof, error) {
	proof, err := d.Driver.AcquireIdle(ctx, k)
	if err == nil {
		select {
		case d.acquired <- proof:
		default:
		}
	}
	return proof, err
}

// SetFastTimeout shortens Codex mode calls (outcome-unknown tests).
func SetFastTimeout(d time.Duration) (restore func()) {
	old := pi.SpeedTimeout
	pi.SpeedTimeout = d
	return func() { pi.SpeedTimeout = old }
}

func piFrameErrors() (tooLarge, invalid error) {
	return rpc.ErrFrameTooLarge, rpc.ErrInvalidFrame
}

func dashboardTestSource(root, ledger string) session.DashboardSource {
	return session.DashboardSource{Reader: activity.Source{AgentDir: root}, Ledger: ledger}
}

func preparePiSpans(ctx context.Context, id, body string, spans []driver.Span, p session.SnapshotPreparation) ([]session.ProjectedSpan, error) {
	return (pisession.SnapshotPreparation{Request: p}).PrepareSpans(ctx, pisession.Header{Type: "session", ID: id}, "", strings.NewReader(body), spans, pisession.SpanOptions{Rich: true})
}

// The driver publishes cumulative usage for a particular run. Use the
// registered worker observer for those counters, not the actor's local state.
func workerUsageLine(h *handle, run int64, id, details string) *view.Working {
	u := newToolUsage(h.childViews(), h.itemDriver())
	u.ApplyToolDetails("worker", id, json.RawMessage(details))
	w := pisession.WorkingState{Started: time.Unix(run, 0), Active: true, Present: true, Turn: 1, Extensions: u}
	return new(w.View())
}

func newPiToolActor(u *toolUsage) (pisession.State, pisession.WorkingState) {
	return pisession.State{}, pisession.WorkingState{Active: true, Extensions: u}
}

func decodePiActorEvent(data string) (pirpc.Event, pisession.ActorRecord, bool) {
	return pirpc.DecodeActorEvent([]byte(data))
}

func decodePiToolBatch(t *testing.T, batch []string) ([]pisession.ActorRecord, []json.RawMessage) {
	t.Helper()
	var records []pisession.ActorRecord
	var raw []json.RawMessage
	for _, data := range batch {
		e, record, ok := decodePiActorEvent(data)
		ref, valid := pirpc.DecodeEvent([]byte(data))
		require.Thatf(t, valid == ok && reflect.DeepEqual(e, ref), "classification differs for %s: %+v vs %+v", data, e, ref)
		if ok {
			records = append(records, record)
			raw = append(raw, []byte(data))
		}
	}
	return records, raw
}

func newPiTestWorking(s *Server) pisession.WorkingState {
	w := pisession.WorkingState{NewExtensions: func() pisession.WorkingUsageObserver {
		return newToolUsage(s.plugins.toolViews(), "pi")
	}}
	w.Reset()
	return w
}

func checkToolUsageActorAndReplay(t *testing.T) func(string, float64, float64) {
	t.Helper()
	s := &Server{}
	var actor pisession.State
	live := newPiTestWorking(s)
	s.plugins.views.Store(toolview.New(usageTemplate(t, "run"), usageTemplate(t, "other")))
	replay := newPiTestWorking(s)
	now := time.Unix(42, 0)
	return func(raw string, in, out float64) {
		t.Helper()
		_, record, ok := decodePiActorEvent(raw)
		require.That(t, ok, raw)
		actor.ApplyActorRecords([]pisession.ActorRecord{record}, &live, now, nil)
		replay.Apply(json.RawMessage(raw), now)
		for _, state := range []*pisession.WorkingState{&live, &replay} {
			w := state.View()
			_, err := json.Marshal(w)
			require.NoError(t, err)
			require.Thatf(t, w.Input == in && w.Output == out, "after %s: got %+v, want %v/%v", raw, w, in, out)
		}
	}
}
