package pi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	rpc "github.com/yaocccc/mogu/internal/daemon/backend/pi/runtime"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type speedCaller func(string, any) (json.RawMessage, error)

func (f speedCaller) CallExtension(_ context.Context, method string, params any) (json.RawMessage, error) {
	return f(method, params)
}

func TestSpeedWriterEvidence(t *testing.T) {
	for _, mode := range []string{"same-default", "late-save", "unknown-apply", "save-retry", "startup-change"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			m := NewSpeedModes(t.TempDir())
			current := "normal"
			sets, applies := 0, 0
			if mode == "save-retry" {
				require.NoError(t, m.Set(ctx, "fast"))
			}
			w := m.Writer(speedCaller(func(method string, params any) (json.RawMessage, error) {
				switch method {
				case "codex-fast.get":
					if mode == "startup-change" {
						require.NoError(t, m.Set(ctx, "fast"))
					}
				case "codex-fast.apply":
					applies++
					if mode == "unknown-apply" && applies == 2 {
						return nil, context.DeadlineExceeded
					}
					current = params.(map[string]string)["level"]
				case "codex-fast.set":
					sets++
					if mode == "save-retry" && sets == 1 {
						return nil, &rpc.ExtensionError{Code: "readonly"}
					}
					if mode == "late-save" || mode == "save-retry" {
						return nil, context.DeadlineExceeded
					}
					current = params.(map[string]string)["level"]
				}
				return json.Marshal(map[string]any{"level": current, "levels": []string{"normal", "fast"}})
			}), func() {})
			defer w.Close()
			require.NoError(t, w.Sync(ctx))
			switch mode {
			case "startup-change":
				require.That(t, current == "fast" && w.Effective() == current && sets == 1, current, sets)
			case "same-default":
				release, err := w.Acquire(ctx, "fast")
				require.NoError(t, err)
				release()
				current = "normal"
				w.Saved(json.RawMessage(`{"level":"normal"}`))
				release, err = w.Acquire(ctx, "fast")
				require.NoError(t, err)
				defer release()
				require.That(t, current == "fast" && w.Effective() == current, current, w.Effective())
			case "unknown-apply":
				_, err := w.Acquire(ctx, "fast")
				require.That(t, err != nil)
				// The timed-out write may land after a read or a later apply.
				err = w.Sync(ctx)
				require.That(t, err != nil && w.Effective() == "" && applies == 2, err, w.Effective(), applies)
			default:
				pe, ok := errors.AsType[*proto.Error](m.Set(ctx, "fast"))
				require.That(t, ok && pe.Code == proto.CodeUnknown, pe)
				if mode == "late-save" {
					w.Saved(json.RawMessage(`{"level":"fast"}`))
					level, _ := m.State()
					require.That(t, level == "fast" && sets == 1, level, sets)
				} else {
					_ = w.Sync(ctx)
					require.That(t, sets == 2, "resent unknown save", sets)
				}
			}
		})
	}
}

func TestSpeedLiveLimits(t *testing.T) {
	ctx := t.Context()
	m := NewSpeedModes(t.TempDir())
	var calls []string
	w := m.Writer(speedCaller(func(method string, _ any) (json.RawMessage, error) {
		calls = append(calls, method)
		if method == "codex-fast.set" {
			return nil, rpc.ErrExtensionUnavailable
		}
		return json.RawMessage(`{"level":"normal","levels":["normal","fast"]}`), nil
	}), func() {})
	defer w.Close()
	require.NoError(t, w.Sync(ctx))
	require.That(t, w.Effective() == "normal" && ModelSpeeds("openai-codex", w)["ultrafast"] == "")
	err := m.Set(ctx, "ultrafast")
	pe, ok := errors.AsType[*proto.Error](err)
	level, rev := m.State()
	require.That(t, ok && pe.Code == proto.CodeBadRequest && level == "normal" && rev == 1, err, level, rev)
	err = m.Set(ctx, "fast")
	require.That(t, err != nil && w.Effective() == "" && len(w.Levels()) == 0, err, w.Effective(), w.Levels())
	require.That(t, slices.Equal(calls, []string{"codex-fast.get", "codex-fast.apply", "codex-fast.set"}), calls)
}

func TestSpeedRetiredDuringRead(t *testing.T) {
	m := NewSpeedModes(t.TempDir())
	require.NoError(t, m.Set(t.Context(), "fast"))
	var w *SpeedWriter
	var calls []string
	w = m.Writer(speedCaller(func(method string, _ any) (json.RawMessage, error) {
		calls = append(calls, method)
		if method == "codex-fast.get" {
			w.Close()
		}
		return json.RawMessage(`{"level":"normal","levels":["normal","fast"]}`), nil
	}), func() {})
	require.That(t, w.Sync(t.Context()) != nil && slices.Equal(calls, []string{"codex-fast.get"}), calls)
	w.Saved(json.RawMessage(`{"level":"normal"}`))
	level, _ := m.State()
	require.That(t, level == "fast" && w.Effective() == "", level, w.Effective())
}
