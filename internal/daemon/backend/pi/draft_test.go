//go:build unix

package pi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiDraftRecordLeaseBeforeLaunch(t *testing.T) {
	f := setup(t)
	rel, err := f.d.ReserveCreatePath(f.cwd)
	require.NoError(t, err)
	rejected := errors.New("lease rejected")
	calls := 0
	b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, CreatePath: rel, RecordLease: func(tag string) error {
		calls++
		st, err := os.Lstat(filepath.Join(f.d.root, rel))
		require.NoError(t, err)
		require.That(t, st.Mode().IsRegular() && st.Size() == 0 && session.SingleLink(st) && tag != "" && tag == InodeTag(st), "wrong selection", tag)
		return rejected
	}})
	if b != nil {
		b.Close()
	}
	_, wireErr := os.Stat(filepath.Join(f.root, "wire.jsonl"))
	require.That(t, calls == 1 && b == nil && errors.Is(err, rejected) && errors.Is(wireErr, os.ErrNotExist), "rejection must precede dispatch", calls, err, wireErr)
	for _, key := range []*driver.NativeKey{nil, &f.k} {
		b, err := f.d.Open(t.Context(), driver.OpenRequest{CWD: f.cwd, Resume: key, RecordLease: func(string) error {
			t.Error("unexpected lease without CreatePath")
			return rejected
		}})
		require.NoError(t, err)
		require.NoError(t, b.Close())
	}
}

func TestPiMCPLaunchFailure(t *testing.T) {
	f := setup(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	f.d.cfg.Bin = filepath.Join(f.root, "missing-executable")
	var revoked bool
	b, err := f.d.Open(t.Context(), driver.OpenRequest{
		CWD: f.cwd, Resume: &f.k, Epoch: 1,
		IssueMCP: func(askquestion.Host) (string, string, func(), error) {
			return "http://127.0.0.1:1/mcp", "test-token", func() { revoked = true }, nil
		},
	})
	require.That(t, b == nil && err != nil && revoked, "launch failure did not revoke the writer grant")
	files, err := os.ReadDir(tmp)
	require.NoError(t, err)
	require.That(t, len(files) == 0, "launch failure left credentials behind")
}

func TestPiDraftZeroWriter(t *testing.T) {
	f, b, rel, ctx := reservedFixture(t)
	k := b.Source().Key
	wrong := k
	wrong.ID = "other"
	_, _, err := f.d.InspectDraft(ctx, wrong, f.cwd)
	discardErr := f.d.DiscardEmptyDraft(ctx, wrong, f.cwd)
	_, statErr := os.Lstat(filepath.Join(f.d.root, rel))
	require.That(t, err != nil && discardErr != nil && statErr == nil, "ignored active creation identity", err, discardErr, statErr)
	require.NoError(t, b.Close())
	require.NoError(t, f.d.DiscardEmptyDraft(ctx, k, f.cwd))
}

func TestPiDraftWriter(t *testing.T) {
	for _, mode := range []string{"empty", "prefilled", "uncertain"} {
		t.Run(mode, func(t *testing.T) {
			f := setup(t)
			if mode != "prefilled" {
				t.Setenv("MOGU_TEST_CONTEXT", "1")
			}
			rel, err := f.d.ReserveCreatePath(f.cwd)
			require.NoError(t, err)
			ctx := t.Context()
			var selected string
			b, err := f.d.Open(ctx, driver.OpenRequest{CWD: f.cwd, CreatePath: rel, RecordLease: func(tag string) error {
				selected = tag
				return nil
			}})
			require.NoError(t, err)
			defer b.Close()
			k := b.Source().Key
			require.That(t, selected != "" && k.Discriminator == selected+":"+rel, "creation did not match lease")
			m, ready, err := f.d.InspectDraft(ctx, k, f.cwd)
			require.That(t, err == nil && m.Key == k && m.CWD == f.cwd && ready == (mode == "prefilled"), m, ready, err)
			require.That(t, errors.Is(f.d.DiscardEmptyDraft(ctx, k, f.cwd), driver.ErrBusy), "active writer")
			if mode == "uncertain" {
				_, err := b.Send(ctx, driver.Input{OperationID: "crash", Text: "/crash-fixture"})
				require.That(t, err != nil && b.Close() != nil, "expected a failed shutdown", err)
			} else {
				require.NoError(t, b.Close())
			}
			err = f.d.DiscardEmptyDraft(ctx, k, f.cwd)
			_, statErr := os.Lstat(filepath.Join(f.d.root, rel))
			if mode == "empty" {
				require.That(t, err == nil && errors.Is(statErr, os.ErrNotExist), err, statErr)
			} else {
				require.That(t, err != nil && statErr == nil, "lost draft", err, statErr)
			}
		})
	}
}

func TestPiDraftHistory(t *testing.T) {
	const (
		setting = `{"type":"thinking_level_change","id":"t","parentId":null,"thinkingLevel":"high"}` + "\n"
		user    = `{"type":"message","id":"u","message":{"role":"user","content":"hello"}}` + "\n"
		answer  = `{"type":"message","id":"a","message":{"role":"assistant","content":[]}}` + "\n"
	)
	for _, tc := range []struct {
		name, body              string
		ready, invalid, discard bool
	}{
		{"zero", "", false, false, true},
		{"header", "", false, false, true},
		{"settings", setting, false, false, true},
		{"model and name", `{"type":"model_change","id":"m","parentId":null,"provider":"p","modelId":"model"}` + "\n" + `{"type":"session_info","id":"n","parentId":"m","name":""}` + "\n", false, false, true},
		{"text blocks", strings.Replace(user, `"hello"`, `[{"type":"text","text":"hello"},{"type":"text","text":""}]`, 1), true, false, false},
		{"envelope child", strings.Replace(user, `"message":`, `"parentToolCallId":"tool","message":`, 1), false, false, false},
		{"duplicate envelope owner", strings.Replace(user, `"message":`, `"parentToolCallId":"tool","parentToolCallId":"","message":`, 1), false, true, false},
		{"aliased envelope owner", strings.Replace(user, `"message":`, `"parentToolCallId":"tool","ParentToolCallID":"","message":`, 1), false, true, false},
		{"duplicate message owner", strings.Replace(user, `"role":`, `"parentToolCallId":"tool","parentToolCallId":"","role":`, 1), false, true, false},
		{"aliased message owner", strings.Replace(user, `"role":`, `"parentToolCallId":"tool","ParentToolCallID":"","role":`, 1), false, true, false},
		{"duplicate parent", user + strings.Replace(setting, `"parentId":null`, `"parentId":null,"parentId":"u"`, 1), false, true, false},
		{"aliased parent", strings.Replace(setting, `"parentId":null`, `"parentId":null,"ParentID":null`, 1), false, true, false},
		{"duplicate message", strings.Replace(setting, `"thinkingLevel"`, `"message":{"role":"user","content":"keep"},"message":null,"thinkingLevel"`, 1), false, true, false},
		{"aliased message", strings.Replace(setting, `"thinkingLevel"`, `"message":{"role":"user","content":"keep"},"Message":null,"thinkingLevel"`, 1), false, true, false},
		{"duplicate content", strings.Replace(user, `"content":`, `"content":null,"content":`, 1), false, true, false},
		{"aliased content", strings.Replace(user, `"content":`, `"content":{},"Content":`, 1), false, true, false},
		{"aliased name", `{"type":"session_info","id":"n","name":"old","Name":"new"}` + "\n", false, true, false},
		{"aliased version", "", false, true, false},
		{"aliased fork", "", false, true, false},
		{"bad setting", strings.Replace(setting, `"high"`, `42`, 1), false, true, false},
		{"bad content", strings.Replace(user, `"hello"`, `{}`, 1), false, true, false},
		{"bad blocks", strings.Replace(answer, `[]`, `[null]`, 1), false, true, false},
		{"ambiguous header", "", false, true, false},
		{"bad parent", strings.Replace(setting, `"parentId":null`, `"parentId":"broken","parentId":null`, 1), false, true, false},
		{"user", user, true, false, false},
		{"assistant", answer, true, false, false},
		{"other branch", user + setting, false, false, false},
		{"child", strings.Replace(answer, `"role"`, `"parentToolCallId":"x","role"`, 1), false, false, false},
		{"partial", strings.TrimSuffix(setting, "\n"), false, true, false},
		{"malformed tail", user + "{\n", false, true, false},
		{"malformed message", `{"type":"message","id":"m","message":{}}` + "\n", false, true, false},
		{"broken branch", strings.Replace(setting, "null", `"missing"`, 1) + user, false, true, false},
		{"duplicate", setting + setting, false, true, false},
		{"large", strings.Repeat(" ", 256<<10) + setting, false, false, false},
		{"wrong id", "", false, true, false},
		{"wrong cwd", "", false, true, false},
		{"wrong namespace", "", false, true, false},
		{"unclean locator", "", false, true, false},
		{"directory", "", false, true, false},
		{"replacement", "", false, true, false},
		{"link", "", false, true, false},
		{"symlink", "", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			path := filepath.Join(f.d.root, "new.jsonl")
			write(t, path)
			st, err := os.Lstat(path)
			require.NoError(t, err)
			k, err := f.d.key("new.jsonl", "new-id", st)
			require.NoError(t, err)
			data := fmt.Sprintf(`{"type":"session","version":3,"id":"new-id","cwd":%q}`+"\n", f.cwd) + tc.body
			cwd := f.cwd
			switch tc.name {
			case "zero":
				data = ""
			case "ambiguous header":
				data = strings.Replace(data, `"id"`, `"id":"other","id"`, 1)
			case "aliased version":
				data = strings.Replace(data, `"version":3`, `"version":2,"Version":3`, 1)
			case "aliased fork":
				data = strings.Replace(data, `"version":3`, `"version":3,"moguFork":{},"MoguFork":null`, 1)
			case "wrong id":
				k.ID = "other"
			case "wrong cwd":
				cwd = f.root
			case "wrong namespace":
				k.Namespace = f.root
			case "unclean locator":
				k.Discriminator = InodeTag(st) + ":project/../new.jsonl"
			case "replacement":
				require.NoError(t, os.Rename(path, path+".old"))
			}
			require.NoError(t, os.WriteFile(path, []byte(data), 0600))
			switch tc.name {
			case "link":
				require.NoError(t, os.Link(path, path+".link"))
			case "symlink", "directory":
				require.NoError(t, os.Rename(path, path+".old"))
				if tc.name == "directory" {
					require.NoError(t, os.Mkdir(path, 0700))
				} else {
					require.NoError(t, os.Symlink(path+".old", path))
				}
			}
			ctx := t.Context()
			m, ready, err := f.d.InspectDraft(ctx, k, cwd)
			if (err != nil) != tc.invalid || ready != tc.ready || err == nil && (m.Key != k || m.CWD != cwd) {
				t.Errorf("inspection: metadata=%+v ready=%v err=%v", m, ready, err)
			}
			err = f.d.DiscardEmptyDraft(ctx, k, cwd)
			if tc.name == "directory" {
				st, statErr := os.Lstat(path)
				require.That(t, err != nil && statErr == nil && st.IsDir(), err, statErr)
				return
			}
			got, readErr := os.ReadFile(path)
			if tc.discard {
				require.That(t, err == nil && errors.Is(readErr, os.ErrNotExist), err, readErr)
			} else {
				require.That(t, err != nil && readErr == nil && string(got) == data, "unsafe disposal", err, readErr)
			}
		})
	}
}
