package pi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pirpc"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

type runState struct {
	Model                     view.ModelInfo
	ThinkingLevel             *string
	IsStreaming, IsCompacting *bool
	PendingMessageCount       *int
}

func (st runState) canDispatch(in driver.Input) error {
	if st.IsCompacting == nil || st.IsStreaming == nil || st.PendingMessageCount == nil || *st.PendingMessageCount < 0 {
		return errors.New("unknown Pi activity")
	}
	if st.ThinkingLevel == nil {
		return errors.New("unknown Pi thinking level")
	}
	// Pi treats streamingBehavior as an ordinary prompt when idle.
	if *st.IsCompacting || (in.Intent == "steer" || in.Intent == "followUp") && !*st.IsStreaming {
		return driver.ErrBusy
	}
	if !*st.IsStreaming && *st.PendingMessageCount == 0 {
		return nil
	}
	if in.Intent == "next" || st.Model.Provider != in.Provider || st.Model.ID != in.Model || in.Thinking != "" && *st.ThinkingLevel != in.Thinking {
		return driver.ErrBusy
	}
	return nil
}

func (b *liveBinding) runState(ctx context.Context) (runState, error) {
	var st runState
	raw, err := b.guard.state(ctx)
	if err != nil {
		return st, err
	}
	if json.Unmarshal(raw, &st) != nil || st.Model.ID == "" || st.Model.Provider == "" {
		return st, errors.New("invalid Pi model state")
	}
	return st, nil
}
func (b *liveBinding) levels(ctx context.Context) ([]string, error) {
	raw, err := pirpc.ThinkingLevels().Write(ctx, b.c, nil)
	if err != nil {
		return nil, err
	}
	var resp struct{ Levels []string }
	if json.Unmarshal(raw, &resp) != nil || resp.Levels == nil {
		return nil, errors.New("invalid Pi thinking levels")
	}
	return resp.Levels, nil
}

func (b *liveBinding) modelRows(ctx context.Context) ([]driver.RouteModel, error) {
	raw, err := pirpc.Models().Write(ctx, b.c, nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Models []struct {
			catalogModel
			Provider string
		}
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Models == nil {
		return nil, errors.New("invalid Pi model catalog")
	}
	scope := EnabledModels(b.d.cfg.AgentDir, b.cwd)
	seen := map[[2]string]bool{}
	var out []driver.RouteModel
	for _, m := range resp.Models {
		key := [2]string{m.Provider, m.ID}
		if m.ID == "" || m.Provider == "" || seen[key] {
			return nil, errors.New("invalid or duplicate Pi model")
		}
		seen[key] = true
		if len(scope) > 0 && len(ConfiguredModels([]view.ModelInfo{{Provider: m.Provider, ID: m.ID}}, scope)) == 0 {
			continue
		}
		out = append(out, driver.RouteModel{SpeedTiers: ModelSpeeds(m.Provider, b.speed), SharedSpeed: true, Model: driver.Model{ID: m.ID, Provider: m.Provider, Name: m.Name}, Images: slices.Contains(m.Input, "image"), Thinking: m.SupportedThinkingLevels()})
	}
	return out, nil
}
func (b *liveBinding) LiveModels(ctx context.Context) ([]driver.RouteModel, error) {
	st, err := b.runState(ctx)
	if err != nil {
		return nil, safeBindingError(err)
	}
	rows, err := b.modelRows(ctx)
	if err != nil {
		return nil, safeBindingError(err)
	}
	for n, m := range rows {
		if m.ID == st.Model.ID && m.Provider == st.Model.Provider {
			rows[n].Thinking, err = b.levels(ctx)
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err != nil {
				rows[n].Thinking = nil
			}
			break
		}
	}
	return rows, nil
}

// Fail before the prompt write, even if an earlier setting change succeeded.
// Setter ACKs alone do not prove Pi actually selected the requested target.
func (b *liveBinding) prepareRoute(ctx context.Context, in driver.Input) error {
	if in.Model == "" || in.Provider == "" {
		return errors.New("Pi route requires provider and model")
	}
	before, err := b.runState(ctx)
	if err != nil {
		return err
	}
	if err := before.canDispatch(in); err != nil {
		return err
	}
	change := before.Model.ID != in.Model || before.Model.Provider != in.Provider
	rows, err := b.modelRows(ctx)
	if err != nil {
		return err
	}
	n := slices.IndexFunc(rows, func(m driver.RouteModel) bool { return in.Model == m.ID && in.Provider == m.Provider })
	if n < 0 || in.Speed != "" && (in.Intent != "next" || b.speed == nil || rows[n].SpeedTiers[in.Speed] == "") {
		return driver.ErrUnavailable
	}
	if len(in.Images) > 0 {
		if !rows[n].Images {
			return errors.New("model does not accept images")
		}
		size := 0
		for _, im := range in.Images {
			size += len(im.Data)
			if size > 16<<20 || !strings.HasPrefix(im.MIMEType, "image/") || strings.TrimSpace(im.Data) == "" {
				return errors.New("invalid image input")
			}
			if !driver.ValidImageData(im.Data, base64.StdEncoding) {
				return errors.New("invalid image encoding")
			}
		}
	}
	if change {
		if _, err = pirpc.SetModel(in.Provider, in.Model).Write(ctx, b.c, nil); err != nil {
			return err
		}
		before, err = b.runState(ctx)
		if err != nil {
			return err
		}
		if err := before.canDispatch(in); err != nil {
			return err
		}
		if before.Model.ID != in.Model || before.Model.Provider != in.Provider {
			return errors.New("Pi did not select requested model")
		}
	}
	if in.Thinking != "" {
		levels, err := b.levels(ctx)
		if err != nil {
			return err
		}
		if !slices.Contains(levels, in.Thinking) {
			return errors.New("unsupported thinking level")
		}
		if *before.ThinkingLevel != in.Thinking {
			if _, err = pirpc.SetThinking(in.Thinking).Write(ctx, b.c, nil); err != nil {
				return err
			}
		}
	}
	actual, err := b.runState(ctx)
	if err != nil {
		return err
	}
	if actual.Model.ID != in.Model || actual.Model.Provider != in.Provider || actual.ThinkingLevel == nil ||
		in.Thinking != "" && *actual.ThinkingLevel != in.Thinking {
		return errors.New("Pi effective settings differ from requested route")
	}
	if err := actual.canDispatch(in); err != nil {
		return err
	}
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, *actual.ThinkingLevel); err != nil {
			return err
		}
	}
	// Sequence the readback before the prompt, not after its (possibly
	// turn-long) acknowledgement. Only the pump assigns event numbers.
	select {
	case b.settings <- settingsDisplay(actual.Model, actual.ThinkingLevel):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		return driver.ErrClosed
	case <-b.joined:
		return driver.ErrClosed
	}
}
