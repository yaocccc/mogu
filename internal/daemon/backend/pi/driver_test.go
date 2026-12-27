//go:build unix

package pi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/daemon/mcp"
	"github.com/yaocccc/mogu/internal/require"
)

type fixture struct {
	root, cwd, file string
	d               *Driver
	k               driver.NativeKey
}

func (f *fixture) resume(t *testing.T, ctx context.Context) driver.Binding {
	t.Helper()
	b, err := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
	require.NoError(t, err)
	return b
}

func write(t *testing.T, path string, lines ...any) {
	t.Helper()
	f, err := os.Create(path)
	require.NoError(t, err)
	for _, v := range lines {
		require.NoError(t, json.NewEncoder(f).Encode(v))
	}
	require.NoError(t, f.Close())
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
		require.NoError(t, os.MkdirAll(dir, 0700))
	}
	t.Setenv("HOME", root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "config"))
	t.Setenv("MOGU_TEST_DIR", root)
	t.Setenv("PI_CODING_AGENT_DIR", agent)
	bin, err := filepath.Abs("../../../../tests/fake_rpc.py")
	require.NoError(t, err)
	write(t, path, hdr("seed-id", cwd), rec("a", "", "native seed"))
	d, err := New(Config{Bin: bin, AgentDir: agent})
	require.NoError(t, err)
	p, err := d.Discover(t.Context(), "")
	require.Thatf(t, err == nil && len(p.Entries) == 1, "seed discovery: %+v, %v", p, err)
	return &fixture{root, cwd, path, d, p.Entries[0].Key}
}

// Err is consulted in the prelaunch callback, after runtime selected the file.
// Replace it synchronously there, without racing a watcher against startup.
type replaceBeforeLease struct {
	context.Context
	path        string
	t           *testing.T
	replacement os.FileInfo
}

func (c *replaceBeforeLease) Err() error {
	if c.replacement == nil {
		if _, err := os.Lstat(c.path); err == nil {
			require.NoError(c.t, os.Rename(c.path, c.path+".original"))
			require.NoError(c.t, os.WriteFile(c.path, nil, 0600))
			c.replacement, err = os.Lstat(c.path)
			require.NoError(c.t, err)
		}
	}
	return c.Context.Err()
}

func TestPiFreshReplacementBeforeLease(t *testing.T) {
	f := setup(t)
	rel, err := f.d.ReserveCreatePath(f.cwd)
	require.NoError(t, err)
	ctx := &replaceBeforeLease{Context: t.Context(), path: filepath.Join(f.d.root, rel), t: t}
	var tags []string
	b, err := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, CreatePath: rel, RecordLease: func(tag string) error {
		tags = append(tags, tag)
		return nil
	}})
	if b != nil {
		b.Close()
	}
	st, statErr := os.Lstat(ctx.path)
	_, wireErr := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, ctx.replacement != nil && statErr == nil && os.SameFile(ctx.replacement, st) && st.Size() == 0, "replacement lost or written", statErr)
	require.That(t, b == nil && err != nil && errors.Is(wireErr, os.ErrNotExist) && len(tags) == 0, "replacement leased or launched", tags, InodeTag(st), err, wireErr)
}

func TestPiMCPPerToolGrant(t *testing.T) {
	f := setup(t)
	f.d.cfg.Args = []string{"--tools", "mcp__mogu__ask_question,mcp__mogu__send_*"}
	var grant mcp.Grant
	b, err := f.d.Open(t.Context(), driver.OpenRequest{
		CWD: f.cwd, Epoch: 1, DisabledTools: []string{QuestionTool},
		MCPTools: []string{"list_subagents", "send_message"},
		IssueMCP: func(g mcp.Grant) (string, string, func(), error) {
			grant = g
			return "http://127.0.0.1:1/mcp", "fixture", func() {}, nil
		},
	})
	require.NoError(t, err)
	defer b.Close()
	require.That(t, grant.Ask == nil && slices.Equal(grant.Tools, []string{"send_message"}), "wrong tool grant", grant.Tools)
}

func TestPiDisabledTools(t *testing.T) {
	const ask = "mcp__mogu__ask_question"
	for _, tc := range []struct {
		name     string
		args     []string
		disabled []string
		exclude  string
		grants   int
	}{
		{"fresh", []string{"--tools", "read,write"}, []string{"write", "My.Extension", ask}, "write,My.Extension," + ask, 0},
		{"resume", []string{"--exclude-tools=" + ask, "-xt", "read,mcp__other__*", "--name", "--exclude-tools", "--api-key", "fixture"}, []string{"edit"}, "read,mcp__other__*,edit", 1},
		{"cli", []string{"-xt", "read", "--exclude-tools", "write, mcp__mogu__*", "--name", "-xt"}, []string{"ls"}, "write, mcp__mogu__*,ls", 0},
		{"unchanged", []string{"-xt", ask}, nil, "", 0},
		{"no-mcp", []string{"--no-mcp"}, []string{"bash"}, "bash", 0},
		{"no-tools", []string{"-nt"}, nil, "", 0},
		{"allowlist", []string{"-t", "read,mcp__other__*"}, nil, "", 0},
		{"allowed", []string{"--tools", "mcp__mogu__*", "--name", "--no-mcp"}, nil, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			args, err := StartupArgs(tc.args)
			require.NoError(t, err)
			f.d.cfg.Args = slices.Clone(args)
			issued := 0
			req := driver.OpenRequest{CWD: f.cwd, Epoch: 1, DisabledTools: tc.disabled, IssueMCP: func(mcp.Grant) (string, string, func(), error) {
				issued++
				return "http://127.0.0.1:1/mcp", "fixture", func() {}, nil
			}}
			if tc.name == "fresh" {
				req.CreatePath, err = f.d.ReserveCreatePath(f.cwd)
				require.NoError(t, err)
				req.RecordLease = func(string) error { return nil }
			} else if tc.name == "resume" {
				req.Resume = &f.k
			}
			b, err := f.d.Open(t.Context(), req)
			require.NoError(t, err)
			require.NoError(t, b.Close())
			require.That(t, slices.Equal(f.d.cfg.Args, args), "mutated instance arguments")
			raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
			require.NoError(t, err)
			var start struct{ Argv []string }
			require.NoError(t, json.NewDecoder(bytes.NewReader(raw)).Decode(&start))
			if tc.exclude != "" {
				args = append(args, "--exclude-tools", tc.exclude)
			}
			require.That(t, issued == tc.grants && slices.Contains(start.Argv, "--extension") == (tc.grants == 1), "unexpected MCP installation", issued, start.Argv)
			require.That(t, len(start.Argv) >= len(args) && slices.Equal(start.Argv[:len(args)], args), start.Argv)
		})
	}
}

func TestMultiBackendPiContract(t *testing.T) {
	drivertest.RunContract(t, func(t *testing.T) drivertest.Fixture {
		f := setup(t)
		t.Setenv("MOGU_TEST_PI_ACK", "started")
		missing := f.k
		missing.Discriminator = "0.0:missing.jsonl"
		return drivertest.Fixture{
			Driver:  f.d,
			Key:     f.k,
			Missing: missing,
			CWD:     f.cwd,
			Text:    "native seed",
			HoldAck: func(t *testing.T) (driver.Input, func()) {
				return driver.Input{OperationID: "barrier-op", Text: "/controller-before-ack"}, func() {
					controls, err := filepath.Glob(filepath.Join(f.root, "control-*.jsonl"))
					require.That(t, err == nil && len(controls) == 1, controls, err)
					file, err := os.OpenFile(controls[0], os.O_APPEND|os.O_WRONLY, 0600)
					require.NoError(t, err)
					_, err = file.WriteString(`{"type":"fixture_prompt_response","success":true,"data":{"disposition":"started"}}` + "\n")
					require.NoError(t, err)
					require.NoError(t, file.Close())
				}
			},
		}
	})
}
func TestMultiBackendPiFixedBoundary(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	lines := []any{hdr("seed-id", f.cwd), rec("a", "", "one"), rec("b", "a", "two"), rec("c", "a", "other branch")}
	write(t, f.file, lines...)
	active, err := f.d.ReadHistory(ctx, f.k, driver.Span{})
	require.Thatf(t, err == nil && active.Through == "c" && len(active.Records) == 2 && active.Records[1].Text == "other branch", "active branch: %+v %v", active, err)
	span := driver.Span{After: "a", Through: "b"}
	sealed, err := f.d.ReadHistory(ctx, f.k, span)
	require.That(t, err == nil && len(sealed.Records) == 1 && sealed.Records[0].Text == "two", sealed, err)
	lines = append(lines, rec("d", "c", "unrelated"))
	write(t, f.file, lines...)
	same, err := f.d.ReadHistory(ctx, f.k, span)
	require.That(t, err == nil && same.Fingerprint == sealed.Fingerprint, "sealed branch drifted", err)
	lines[1] = rec("a", "", "edited ancestor")
	write(t, f.file, lines...)
	changed, err := f.d.ReadHistory(ctx, f.k, span)
	require.That(t, err == nil && changed.Fingerprint != sealed.Fingerprint, "ancestor edit undetected", err)
	for _, n := range []any{rec("e", "missing", "gap"), rec("e", "e", "loop"), rec("b", "c", "duplicate")} {
		write(t, f.file, append(lines, n)...)
		_, err := f.d.ReadHistory(ctx, f.k, driver.Span{})
		require.That(t, errors.Is(err, driver.ErrHistory), "invalid chain accepted", err)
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
	require.NoError(t, os.Rename(f.file, f.file+".old"))
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "replacement"))
	err := open(f.k)
	require.That(t, errors.Is(err, driver.ErrHistory), "replaced inode accepted", err)
	bad := f.k
	bad.Discriminator = "fake:../outside.jsonl"
	_, err = f.d.ReadHistory(ctx, bad, driver.Span{})
	require.That(t, errors.Is(err, driver.ErrHistory), err)
	require.NoError(t, os.Remove(f.file))
	require.NoError(t, os.Symlink(f.file+".old", f.file))
	err = open(f.k)
	require.That(t, errors.Is(err, driver.ErrHistory), "symlink accepted", err)
	_, err = os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, errors.Is(err, os.ErrNotExist), "failed validation started Pi", err)
}

func TestMultiBackendPiActiveBindingAndUnacknowledgedSend(t *testing.T) {
	f := setup(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req := driver.OpenRequest{Resume: &f.k, CWD: f.cwd, Epoch: 7}
	b, err := f.d.Open(ctx, req)
	require.NoError(t, err)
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
	written := make(chan struct{})
	sender := b.(driver.WriteBarrier)
	go func() {
		r, e := sender.SendWritten(q, driver.Input{OperationID: "ask", Text: "/ask"}, written)
		ch <- result{r, e}
	}()
	var seq uint64
	for {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case e, ok := <-b.Events():
			require.That(t, ok && e.Source == b.Source() && e.Seq > seq, "bad event", e)
			seq = e.Seq
			if e.Kind != driver.ApprovalRequested {
				continue
			}
			require.That(t, e.ItemID != "", "approval lost native id")
			// The peer can emit the question before the writer publishes
			// completion. Cancel only the ACK wait: cancelling an in-flight
			// write can intentionally force shutdown and fail Close.
			select {
			case <-written:
				stop()
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		break
	}
	select {
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	case out := <-ch:
		require.That(t, out.r.State == driver.Unknown && errors.Is(out.e, driver.ErrDeliveryUnknown), "ambiguous send classified", out)
	}
	require.NoError(t, b.Close())
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.NoError(t, err)
	n := 0
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.Contains(line, `"kind": "command"`) && strings.Contains(line, `"message": "/ask"`) {
			n++
		}
	}
	require.Thatf(t, n == 1, "prompt count %d", n)
}
func TestMultiBackendPiColdModelsAndGuardedSend(t *testing.T) {
	f := setup(t)
	write(t, filepath.Join(f.d.cfg.AgentDir, "models-store.json"), map[string]any{"local": map[string]any{"models": []any{map[string]string{"id": "same", "name": "Local hint"}}}})
	other := filepath.Join(f.root, "outside")
	require.NoError(t, os.Mkdir(other, 0700))
	write(t, filepath.Join(other, "settings.json"), map[string]string{"defaultProvider": "outside", "defaultModel": "untrusted"})
	require.NoError(t, os.Symlink(other, filepath.Join(f.cwd, ".pi")))
	models, err := f.d.Models(t.Context(), f.cwd)
	require.That(t, err == nil && len(models) == 1 && models[0].Provider == "local", models, err)
	cfg := ReadPreviewConfig(f.d.cfg.AgentDir, f.cwd)
	require.That(t, cfg.defaultProvider == "", "preview followed project symlink")
	_, err = os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, errors.Is(err, os.ErrNotExist), "preview spawned Pi", err)
	req := driver.OpenRequest{Resume: &f.k, CWD: f.cwd, Epoch: 2}
	b, err := f.d.Open(t.Context(), req)
	require.NoError(t, err)
	defer b.Close()
	require.NoError(t, os.Rename(f.file, f.file+".old"))
	write(t, f.file, hdr("seed-id", f.cwd), rec("a", "", "replacement"))
	r, err := b.Send(t.Context(), driver.Input{OperationID: "never", Text: "do not send"})
	require.That(t, errors.Is(err, driver.ErrHistory) && r.State == driver.NotWritten, r, err)
	raw, err := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, err == nil && !strings.Contains(string(raw), "do not send"), "guarded send reached Pi", err)
}

func TestMultiBackendPiMetadataOnlyPagination(t *testing.T) {
	f := setup(t)
	for i := range pageSize + 1 {
		file := filepath.Join(filepath.Dir(f.file), fmt.Sprintf("%03d.jsonl", i))
		h, err := json.Marshal(hdr(fmt.Sprintf("id-%03d", i), f.cwd))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(file, append(h, []byte("\nnot JSON, must not parse during discovery\n")...), 0600))
	}
	ctx := t.Context()
	p, err := f.d.Discover(ctx, "")
	require.That(t, err == nil && p.Next != "" && len(p.Entries) == pageSize, len(p.Entries), p.Next, err)
	q, err := f.d.Discover(ctx, p.Next)
	require.That(t, err == nil && len(q.Entries) == 2 && q.Next == "", len(q.Entries), q.Next, err)
	seen := map[driver.NativeKey]bool{}
	for _, e := range append(p.Entries, q.Entries...) {
		require.That(t, !seen[e.Key], "duplicate", e.Key)
		seen[e.Key] = true
	}
	_, err = f.d.Discover(ctx, "gone.jsonl")
	require.That(t, err != nil, "stale scan presented as complete")
}

func TestPiOpenPreCreationWrapsErrCreateNotWritten(t *testing.T) {
	f := setup(t)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	// Pre-creation failures with Resume == nil MUST wrap driver.ErrCreateNotWritten.
	cases := []struct {
		name string
		ctx  context.Context
		bin  string
		req  driver.OpenRequest
		want error
	}{
		{"canceled", canceled, "", driver.OpenRequest{CWD: f.cwd, Epoch: 1}, context.Canceled},
		{"relative-cwd", t.Context(), "", driver.OpenRequest{CWD: "relative", Epoch: 1}, nil},
		{"missing-cwd", t.Context(), "", driver.OpenRequest{CWD: filepath.Join(f.root, "missing"), Epoch: 1}, os.ErrNotExist},
		{"invalid-create-path", t.Context(), "", driver.OpenRequest{CWD: f.cwd, CreatePath: "../escape.jsonl", Epoch: 1}, driver.ErrHistory},
		{"issue-mcp-error", t.Context(), "", driver.OpenRequest{CWD: f.cwd, Epoch: 1, IssueMCP: func(mcp.Grant) (string, string, func(), error) {
			return "", "", nil, errors.New("mcp unavailable")
		}}, driver.ErrUnavailable},
		{"missing-bin", t.Context(), filepath.Join(f.root, "no-such-pi"), driver.OpenRequest{CWD: f.cwd, Epoch: 1}, driver.ErrUnavailable},
	}
	for _, tc := range cases {
		t.Run("create/"+tc.name, func(t *testing.T) {
			origBin := f.d.cfg.Bin
			if tc.bin != "" {
				f.d.cfg.Bin = tc.bin
				defer func() { f.d.cfg.Bin = origBin }()
			}
			b, err := f.d.Open(tc.ctx, tc.req)
			if b != nil {
				_ = b.Close()
			}
			require.Thatf(t, b == nil && errors.Is(err, driver.ErrCreateNotWritten), "expected ErrCreateNotWritten, got binding=%v err=%v", b, err)
			if tc.want != nil {
				require.Thatf(t, errors.Is(err, tc.want), "expected %v, got %v", tc.want, err)
			}
		})
	}

	// RecordLease rejection with Resume == nil also wraps ErrCreateNotWritten.
	t.Run("create/lease-rejected", func(t *testing.T) {
		rel, err := f.d.ReserveCreatePath(f.cwd)
		require.NoError(t, err)
		rejected := errors.New("lease rejected")
		b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, CreatePath: rel, RecordLease: func(string) error { return rejected }})
		require.That(t, b == nil && errors.Is(err, driver.ErrCreateNotWritten) && errors.Is(err, rejected), b, err)
	})

	// Resume failures MUST NOT wrap driver.ErrCreateNotWritten.
	t.Run("resume/not-wrapped", func(t *testing.T) {
		b, err := f.d.Open(canceled, driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
		require.That(t, b == nil && errors.Is(err, context.Canceled) && !errors.Is(err, driver.ErrCreateNotWritten), b, err)
		origBin := f.d.cfg.Bin
		f.d.cfg.Bin = filepath.Join(f.root, "no-such-pi")
		defer func() { f.d.cfg.Bin = origBin }()
		b, err = f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: &f.k, Epoch: 1})
		require.That(t, b == nil && errors.Is(err, driver.ErrUnavailable) && !errors.Is(err, driver.ErrCreateNotWritten), b, err)
	})
}
