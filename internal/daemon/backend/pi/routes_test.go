//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestMultiBackendNativeRoutePreflight(t *testing.T) {
	f := setup(t)
	bin := filepath.Join(f.root, "routes-peer")
	const peer = `#!/usr/bin/env python3
import json,sys,os,pathlib
root=pathlib.Path(os.environ['MOGU_TEST_DIR']); path=sys.argv[sys.argv.index('--session')+1];assert pathlib.Path(path).is_relative_to(root)
models=[dict(provider='p',id=i,input=['text','image']) for i in ('m1','m2','hidden')]+[dict(provider='p',id='m3',input=['text'])]; model=models[0]; level='low'; busy=False; held=None
for line in sys.stdin:
 q=json.loads(line); t=q['type']; d={}
 with (root/'log').open('a') as out:out.write(line)
 if t=='get_state':
  d=dict(sessionFile=path,sessionId='seed-id',model=model,thinkingLevel=level,isStreaming=busy,isCompacting=False,pendingMessageCount=0)
  if (root/'drift').exists():d.update(json.loads((root/'drift').read_text()))
 elif t=='get_available_models':
  d={'models':models}
  if (root/'end-during-preflight').exists():busy=False
 elif t=='get_available_thinking_levels':d={'levels':['low','high']}
 elif t=='set_model' and not (root/'stale-ack').exists():model=next(m for m in models if m['id']==q['modelId'] and m['provider']==q['provider'])
 elif t=='set_thinking_level':level=q['level']
 elif t=='prompt':
  busy=True; d=dict(disposition='queued')
  if 'streamingBehavior' not in q: held=q['id'];continue
  if held:print(json.dumps(dict(type='response',command='prompt',id=held,success=True,data=dict(disposition='started'))),flush=True);held=None
 print(json.dumps(dict(type='response',command=t,id=q['id'],success=True,data=d)),flush=True)
`
	require.NoError(t, os.WriteFile(bin, []byte(peer), 0700))
	f.d.cfg.Bin = bin
	write(t, filepath.Join(f.d.cfg.AgentDir, "models-store.json"), map[string]any{"p": map[string]any{"models": []map[string]any{{"id": "m1", "input": []string{"text"}}, {"id": "m2", "input": []string{"image"}}, {"id": "hidden"}}}})
	write(t, filepath.Join(f.d.cfg.AgentDir, "settings.json"), map[string]any{"enabledModels": []string{"hidden"}})
	require.NoError(t, os.Mkdir(filepath.Join(f.cwd, ".pi"), 0700))
	write(t, filepath.Join(f.cwd, ".pi", "settings.json"), map[string]any{"enabledModels": []string{"p/m*"}})
	rows, err := f.d.RouteModels(t.Context(), f.cwd)
	require.That(t, err == nil && len(rows) == 2 && rows[0].ID == "m1" && !rows[0].Images && rows[1].ID == "m2" && rows[1].Images, rows, err)
	b := f.resume(t, t.Context())
	defer b.Close()
	rows, err = b.(driver.LiveCatalog).LiveModels(t.Context(), nil)
	require.That(t, err == nil && len(rows) == 3 && slices.Contains(rows[0].Thinking, "high") && rows[0].Images && rows[2].ID == "m3" && !rows[2].Images, rows, err)
	idx := 0
	send := func(in driver.Input, accepted bool) {
		t.Helper()
		idx++
		in.OperationID = strconv.Itoa(idx)
		r, err := b.Send(t.Context(), in)
		require.Thatf(t, accepted && r.State == driver.Accepted && err == nil || !accepted && r.State == driver.NotWritten && err != nil, "%s -> %+v, %v", in.Intent, r, err)
	}
	in := driver.Input{OperationID: "1", Text: "fixture", Model: "hidden", Provider: "p", Thinking: "high", Intent: "next"}
	send(in, false)
	// Other models advertising images do not grant m3 that capability.
	send(driver.Input{Intent: "next", Provider: "p", Model: "m3", Text: "fixture", Images: []driver.Image{{MIMEType: "image/png", Data: "eA=="}}}, false)
	in.Model = "m2"
	marker := filepath.Join(f.root, "stale-ack")
	require.NoError(t, os.WriteFile(marker, nil, 0600))
	send(in, false)
	require.NoError(t, os.Remove(marker))
	in.Images = []driver.Image{{MIMEType: "image/png", Data: "eA=="}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	written := make(chan struct{})
	done := make(chan error, 1)
	first := in
	first.OperationID = "held"
	go func() {
		r, err := b.(driver.WriteBarrier).SendWritten(ctx, first, written)
		if err == nil && r.State != driver.Accepted {
			err = errors.New("first prompt not accepted")
		}
		done <- err
	}()
	select {
	case <-written:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	in.Intent = "steer"
	send(in, true)
	require.NoError(t, <-done)
	in.Intent = "followUp"
	send(in, true)
	// Keep the requested route valid and change only the native observation.
	// Neither active intent may repair it, even for a supported level.
	drift := filepath.Join(f.root, "drift")
	for _, state := range []map[string]any{
		{"model": driver.Model{Provider: "other", ID: "m2"}},
		{"model": driver.Model{Provider: "p", ID: "m1"}},
		{"thinkingLevel": "low"},
	} {
		write(t, drift, state)
		in.Intent = "steer"
		send(in, false)
		in.Intent = "followUp"
		send(in, false)
	}
	implicit := in
	implicit.Thinking = ""
	var observed string
	implicit.ConfirmSettings = func(_ context.Context, level string) error {
		observed = level
		return nil
	}
	send(implicit, true)
	require.That(t, observed == "low", observed)
	require.NoError(t, os.Remove(drift))
	in.Intent = "next"
	send(in, false)
	in.Intent = "steer"
	in.Model = "m1"
	send(in, false)
	in.Model = "m2"
	in.Thinking = "unsupported"
	send(in, false)
	// The initial state allows steering, but the turn ends while listing
	// models. Neither this send nor a subsequent idle steer may write.
	in.Thinking = "high"
	require.NoError(t, os.WriteFile(filepath.Join(f.root, "end-during-preflight"), nil, 0600))
	send(in, false)
	send(in, false)
	// The same stale active-turn check applies to followUp. Native Pi
	// otherwise treats it as an ordinary prompt on an idle writer.
	in.Intent = "followUp"
	send(in, false)
	raw, err := os.ReadFile(filepath.Join(f.root, "log"))
	require.NoError(t, err)
	var seen []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var cmd struct {
			Type, Provider, ModelID, Level, StreamingBehavior string
			Images                                            []struct{ Type, Data, MIMEType string }
		}
		require.NoError(t, json.Unmarshal([]byte(line), &cmd))
		switch cmd.Type {
		case "set_model":
			seen = append(seen, "model:"+cmd.Provider+"/"+cmd.ModelID)
		case "set_thinking_level":
			seen = append(seen, "level:"+cmd.Level)
		case "prompt":
			seen = append(seen, "prompt:"+cmd.StreamingBehavior)
			require.That(t, len(cmd.Images) == 1 && cmd.Images[0].Data == "eA==" && cmd.Images[0].MIMEType == "image/png" && cmd.Images[0].Type == "image", cmd)
		}
	}
	require.That(t, slices.Equal(seen, []string{"model:p/m2", "model:p/m2", "level:high", "prompt:", "prompt:steer", "prompt:followUp", "prompt:followUp"}), seen)
}
