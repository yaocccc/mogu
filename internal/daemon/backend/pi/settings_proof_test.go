//go:build linux

package pi

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestPiThinkingProof(t *testing.T) {
	t.Parallel()
	for _, level := range []string{"omit", "null", "42", `""`} {
		t.Run(level, func(t *testing.T) {
			t.Parallel()
			f := setup(t)
			f.setEnv("MOGU_TEST_PI_STATE_THINKING", level)
			bin, err := filepath.Abs("../../testdata/handoff_pi.py")
			require.NoError(t, err)
			f.d.cfg.Bin = bin
			ctx := t.Context()
			b := f.resume(t, ctx).(*binding)
			defer b.Close()
			initial := b.InitialState()
			confirmed := false
			in := driver.Input{OperationID: "proof", Intent: "next", Text: "proof", Provider: "test", Model: "fixture-model"}
			in.ConfirmSettings = func(_ context.Context, thinking string) error {
				require.That(t, thinking == "", thinking)
				confirmed = true
				return nil
			}
			r, err := b.Send(ctx, in)
			raw, readErr := os.ReadFile(filepath.Join(f.root, "wire.jsonl"))
			require.NoError(t, readErr)
			prompts := strings.Count(string(raw), "settings_at_prompt")
			if level == `""` {
				require.That(t, err == nil && r.State == driver.Accepted && confirmed && prompts == 1, r, err, confirmed, prompts)
				require.That(t, initial != nil && initial.Thinking != nil && *initial.Thinking == "", initial)
			} else {
				require.That(t, err != nil && r.State == driver.NotWritten && !confirmed && prompts == 0, r, err, confirmed, prompts)
				require.That(t, initial != nil && initial.Thinking == nil, initial)
			}
			require.That(t, initial.Model != nil && initial.Model.ID == in.Model && initial.Model.Provider == in.Provider &&
				initial.Compacting != nil && !*initial.Compacting, initial)
		})
	}
}
