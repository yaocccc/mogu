//go:build linux

package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

// Take the completion off the unbuffered actor queue ourselves so changes
// between the read and the reply are deterministic, without production hooks.
func TestFilePreviewDeferred(t *testing.T) {
	cwd := filepath.Join(t.TempDir(), ".config", "mogu", "worktrees", "topic")
	require.NoError(t, os.MkdirAll(cwd, 0700))
	page := []byte("<p>private")
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "page.html"), page, 0600))
	for _, change := range []string{"disconnect", "unsubscribe", "epoch", "cwd", "membership", "backpressure"} {
		t.Run(change, func(t *testing.T) {
			s := &Server{ctx: t.Context(), previewSlots: make(chan struct{}, 1)}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			p := &peer{s: s, ctx: ctx, cancel: cancel, out: make(chan outgoing, 2)}
			h := newHandle(s, "", cwd)
			bindColdPiHistory(t, h)
			h.subscribeTestPeer(p, proto.SessionRef{})
			s.handles = map[string]*handle{h.id: h}
			v := proto.FSPreviewParams{Session: h.id, BindingEpoch: new(uint64), Path: "page.html"}
			start := func(id uint64) func() {
				t.Helper()
				h.startPreview(p, id, v)
				var finish func()
				select {
				case finish = <-h.jobs:
				case msg := <-p.out:
					t.Fatalf("preview replied before actor completion: %s", msg.data)
				case <-time.After(3 * time.Second):
					t.Fatal("preview did not post completion")
				}
				h.ops.Wait()
				require.That(t, len(s.previewSlots) == 1 && len(p.out) == 0)
				return finish
			}
			ackPreview := func(id uint64) {
				t.Helper()
				require.That(t, len(p.out) > 0)
				msg := <-p.out
				require.That(t, msg.after != nil && len(s.previewSlots) == 1)
				var reply proto.Frame
				require.NoError(t, json.Unmarshal(msg.data, &reply))
				require.That(t, reply.ID == id && reply.Error == nil, reply.Error)
				var result proto.FSPreviewResult
				require.NoError(t, json.Unmarshal(reply.Result, &result))
				require.That(t, result.Path == v.Path && result.Data == base64.StdEncoding.EncodeToString(page))
				msg.after()
			}

			// Prove this subscription can read the file before invalidating a pending reply.
			start(1)()
			ackPreview(1)
			require.That(t, len(s.previewSlots) == 0 && len(p.out) == 0)
			finish := start(2)
			switch change {
			case "disconnect":
				cancel()
			case "unsubscribe":
				delete(h.subs, p)
			case "epoch":
				h.routes.epoch++
			case "cwd":
				h.state.Cwd = t.TempDir()
			case "membership":
				// Change only the catalog; the actor still holds the original selection.
				require.NoError(t, s.index.RecordNativeDeletion(ctx, h.logicalID, h.nativeRef.Key))
				current, err := s.index.NativeRef(ctx, h.logicalID)
				require.NoError(t, err)
				require.That(t, current.Availability == "deleted" && h.nativeRef.Availability == "available")
			}
			finish()
			if change == "disconnect" {
				require.That(t, len(p.out) == 0 && len(s.previewSlots) == 0)
				return
			}
			if change == "backpressure" {
				h.startPreview(p, 3, v)
				require.That(t, len(p.out) == 2)
				ackPreview(2)
			}
			require.That(t, len(p.out) == 1)
			var reply proto.Frame
			require.NoError(t, json.Unmarshal((<-p.out).data, &reply))
			require.That(t, reply.Error != nil && len(reply.Result) == 0 && len(s.previewSlots) == 0)
			if change == "backpressure" {
				require.That(t, reply.ID == 3 && reply.Error.Code == proto.CodeBusy)
			} else {
				require.That(t, reply.ID == 2 && reply.Error.Code == proto.CodeNotFound)
			}
		})
	}
}
