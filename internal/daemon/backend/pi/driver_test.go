//go:build unix

package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
)

type fixture struct {
	root, cwd, file string
	d               *Driver
	k               driver.NativeKey
}

func write(t *testing.T, path string, lines ...any) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range lines {
		if err = json.NewEncoder(f).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
}
func hdr(id, cwd string) any { return map[string]string{"type": "session", "id": id, "cwd": cwd} }
func rec(id, parent, text string) any {
	return map[string]any{"type": "message", "id": id, "parentId": parent, "message": map[string]string{"role": "user", "content": text}}
}
func setup(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	cwd := filepath.Join(root, "project")
	path := filepath.Join(agent, "sessions", "project", "seed.jsonl")
	for _, dir := range []string{cwd, filepath.Dir(path)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	bin, err := filepath.Abs("../../../../tests/fake_rpc.py")
	if err != nil {
		t.Fatal(err)
	}
	write(t, path, hdr("seed-id", cwd), rec("a", "", "native seed"))
	d, err := New(Config{Bin: bin, AgentDir: agent})
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.Discover(t.Context(), "")
	if err != nil || len(p.Entries) != 1 {
		t.Fatalf("seed discovery: %+v, %v", p, err)
	}
	return &fixture{root, cwd, path, d, p.Entries[0].Key}
}
func TestMultiBackendPiContract(t *testing.T) {
	drivertest.RunContract(t, func(t *testing.T) drivertest.Fixture {
		f := setup(t)
		t.Setenv("MOGU_TEST_PI_ACK", "started")
		missing := f.k
		missing.Discriminator = "0.0:missing.jsonl"
		return drivertest.Fixture{Driver: f.d, Key: f.k, Missing: missing, CWD: f.cwd, Text: "native seed"}
	})
}
func TestMultiBackendPiFixedBoundary(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	lines := []any{hdr("seed-id", f.cwd), rec("a", "", "one"), rec("b", "a", "two"), rec("c", "a", "other branch")}
	write(t, f.file, lines...)
	active, err := f.d.ReadHistory(ctx, f.k, driver.Span{})
	if err != nil || active.Through != "c" || len(active.Records) != 2 || active.Records[1].Text != "other branch" {
		t.Fatalf("active branch: %+v %v", active, err)
	}
	span := driver.Span{After: "a", Through: "b"}
	sealed, err := f.d.ReadHistory(ctx, f.k, span)
	if err != nil || len(sealed.Records) != 1 || sealed.Records[0].Text != "two" {
		t.Fatal(sealed, err)
	}
	lines = append(lines, rec("d", "c", "unrelated"))
	write(t, f.file, lines...)
	same, err := f.d.ReadHistory(ctx, f.k, span)
	if err != nil || same.Fingerprint != sealed.Fingerprint {
		t.Fatal("sealed branch drifted", err)
	}
	lines[1] = rec("a", "", "edited ancestor")
	write(t, f.file, lines...)
	changed, err := f.d.ReadHistory(ctx, f.k, span)
	if err != nil || changed.Fingerprint == sealed.Fingerprint {
		t.Fatal("ancestor edit undetected", err)
	}
	for _, n := range []any{rec("e", "missing", "gap"), rec("e", "e", "loop"), rec("b", "c", "duplicate")} {
		write(t, f.file, append(lines, n)...)
		if _, err := f.d.ReadHistory(ctx, f.k, driver.Span{}); !errors.Is(err, driver.ErrHistory) {
			t.Fatal("invalid chain accepted", err)
		}
	}
}
func TestMultiBackendPiRejectsReplacedAndEscaped(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	open := func(k driver.NativeKey) error {
		b, err := f.d.Open(ctx, driver.OpenRequest{Resume: &k, CWD: f.cwd})
		if b != nil {
			b.Close()
		}
		return err
	}
	if err := os.Rename(f.file, f.file+".old"); err != nil {
		t.Fatal(err)
	}
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "replacement"))
	if err := open(f.k); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("replaced inode accepted", err)
	}
	bad := f.k
	bad.Discriminator = "fake:../outside.jsonl"
	if _, err := f.d.ReadHistory(ctx, bad, driver.Span{}); !errors.Is(err, driver.ErrHistory) {
		t.Fatal(err)
	}
	if err := os.Remove(f.file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.file+".old", f.file); err != nil {
		t.Fatal(err)
	}
	if err := open(f.k); !errors.Is(err, driver.ErrHistory) {
		t.Fatal("symlink accepted", err)
	}
	if _, err := os.Stat(filepath.Join(f.root, "wire.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed validation started Pi", err)
	}
}
func TestMultiBackendPiLeaseAndUnacknowledgedSend(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := driver.OpenRequest{Resume: &f.k, CWD: f.cwd, Epoch: 7}
	b, err := f.d.Open(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if other, err := f.d.Open(ctx, req); !errors.Is(err, driver.ErrBusy) {
		if other != nil {
			other.Close()
		}
		t.Fatal("second writer", err)
	}
	q, stop := context.WithCancel(ctx)
	defer stop()
	type result struct {
		r driver.Receipt
		e error
	}
	ch := make(chan result, 1)
	go func() { r, e := b.Send(q, driver.Input{OperationID: "ask", Text: "/ask"}); ch <- result{r, e} }()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case e, ok := <-b.Events():
			if !ok || e.Source != b.Source() || e.Seq <= seq {
				t.Fatal("bad event", e)
			}
			seq = e.Seq
			if e.Kind != driver.ApprovalRequested {
				continue
			}
			if e.ItemID == "" {
				t.Fatal("approval lost native id")
			}
			stop()
		}
		break
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case out := <-ch:
		if out.r.State != driver.Unknown || !errors.Is(out.e, driver.ErrDeliveryUnknown) {
			t.Fatal("ambiguous send classified", out)
		}
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"kind": "command"`) && strings.Contains(line, `"message": "/ask"`) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("prompt count %d", n)
	}
}
func TestMultiBackendPiColdModelsAndGuardedSend(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.d.cfg.AgentDir, "models-store.json"), map[string]any{"local": map[string]any{"models": []any{map[string]string{"id": "same", "name": "Local hint"}}}})
	other := filepath.Join(f.root, "outside")
	if err := os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(other, "settings.json"), map[string]string{"defaultProvider": "outside", "defaultModel": "untrusted"})
	if err := os.Symlink(other, filepath.Join(f.cwd, ".pi")); err != nil {
		t.Fatal(err)
	}
	models, err := f.d.Models(t.Context(), f.cwd)
	if err != nil || len(models) != 1 || models[0].Provider != "local" {
		t.Fatal(models, err)
	}
	cfg := ReadPreviewConfig(f.d.cfg.AgentDir, f.cwd)
	if cfg.defaultProvider != "" {
		t.Fatal("preview followed project symlink")
	}
	if _, err := os.Stat(filepath.Join(f.root, "wire.jsonl")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview spawned Pi", err)
	}
	req := driver.OpenRequest{Resume: &f.k, CWD: f.cwd, Epoch: 2}
	b, err := f.d.Open(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := os.Rename(f.file, f.file+".old"); err != nil {
		t.Fatal(err)
	}
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "replacement"))
	r, err := b.Send(t.Context(), driver.Input{OperationID: "never", Text: "do not send"})
	if !errors.Is(err, driver.ErrHistory) || r.State != driver.NotWritten {
		t.Fatal(r, err)
	}
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	if err != nil || strings.Contains(string(raw), "do not send") {
		t.Fatal("guarded send reached Pi", err)
	}
}

func TestMultiBackendPiMetadataOnlyPagination(t *testing.T) {
	f := setup(t)
	for i := range pageSize + 1 {
		file := filepath.Join(filepath.Dir(f.file), fmt.Sprintf("%03d.jsonl", i))
		h, err := json.Marshal(hdr(fmt.Sprintf("id-%03d", i), f.cwd))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, append(h, []byte("\nnot JSON, must not parse during discovery\n")...), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	p, err := f.d.Discover(ctx, "")
	if err != nil || p.Next == "" || len(p.Entries) != pageSize {
		t.Fatal(len(p.Entries), p.Next, err)
	}
	q, err := f.d.Discover(ctx, p.Next)
	if err != nil || len(q.Entries) != 2 || q.Next != "" {
		t.Fatal(len(q.Entries), q.Next, err)
	}
	seen := map[driver.NativeKey]bool{}
	for _, e := range append(p.Entries, q.Entries...) {
		if seen[e.Key] {
			t.Fatal("duplicate", e.Key)
		}
		seen[e.Key] = true
	}
	if _, err := f.d.Discover(ctx, "gone.jsonl"); err == nil {
		t.Fatal("stale scan presented as complete")
	}
}
