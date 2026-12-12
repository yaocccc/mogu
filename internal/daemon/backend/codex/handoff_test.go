//go:build unix

package codex

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/handoff"
	"github.com/yaocccc/mogu/internal/require"
)

func TestSelectedModelBudgetEvidence(t *testing.T) {
	m := budgetModel{Model: "other", InputModalities: []string{"text"}, ContextWindow: 8192}
	for _, cfg := range []string{"default", ""} {
		n, e := modelRoom(m, cfg, 0, 96)
		require.That(t, e == nil && n == 4000, "per-model window ignored", n, e)
	}
	m.ContextWindow = 0
	if _, e := modelRoom(m, "default", 8192, 96); !errors.Is(e, handoff.Reason("handoff_model_window_unconfirmed")) {
		t.Fatal("borrowed unrelated model window", e)
	}
	m.IsDefault = true
	if n, e := modelRoom(m, "", 8192, 96); e != nil || n != 4000 {
		t.Fatal("effective default lost", n, e)
	}
	m.InputModalities = nil
	if _, e := modelRoom(m, "", 8192, 96); !errors.Is(e, handoff.Reason("handoff_model_text_input_unconfirmed")) {
		t.Fatal("missing modality accepted", e)
	}
}
func TestCodexPagedNonDefaultBudget(t *testing.T) {
	r := setup(t)
	bin := filepath.Join(r.root, "budget-peer")
	const peer = `#!/usr/bin/env python3
import json,os,sys
from pathlib import Path
home=Path(os.environ['CODEX_HOME']);assert home.parent.name.startswith('mogu-e2e.') and home.parent.parent==Path('/tmp')
for line in sys.stdin:
 q=json.loads(line);method=q['method']
 if method=='initialized': continue
 if method=='initialize': result={'codexHome':str(home),'userAgent':'fixture','platformFamily':'unix','platformOs':'linux'}
 elif method=='model/list':
  page=q['params'].get('cursor')=='second';result={'data':[{'model':'second' if page else 'default','contextWindow':8192 if page else 65536,'inputModalities':['text']}],'nextCursor':None if page else 'second'}
 elif method=='config/read':result={'config':json.loads((home/'fixture.json').read_text())}
 else: raise ValueError('unexpected method')
 print(json.dumps({'id':q['id'],'result':result}),flush=True)
`
	require.NoError(t, os.WriteFile(bin, []byte(peer), 0700))
	r.d.bin = bin
	in := input("fixture task")
	in.Model = "second"
	for _, cfg := range []string{`{"model":"default","model_context_window":65536}`, `{"model":"","model_context_window":null}`} {
		r.config(t, cfg)
		room, e := r.d.PrefixBudget(t.Context(), r.cwd, in)
		require.That(t, e == nil && room == 4096-len(in.Text), "selected model evidence not used", room, e)
	}
}
func TestCodexHandoffImageReadbackReason(t *testing.T) {
	r := setup(t)
	in := input("task")
	in.Images = []driver.Image{{MIMEType: "image/png", Data: "eA=="}}
	if _, e := r.d.PrefixBudget(t.Context(), r.cwd, in); !errors.Is(e, handoff.Reason("handoff_image_readback_unsupported")) {
		t.Fatal(e)
	}
	in.Images = nil
	in.Model = "codex-fixture-mini"
	if _, e := r.d.PrefixBudget(t.Context(), r.cwd, in); !errors.Is(e, handoff.Reason("handoff_model_window_unconfirmed")) {
		t.Fatal("nondefault with no native window should fail", e)
	}
}
