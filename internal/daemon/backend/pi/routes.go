package pi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/backend/pi/session"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/view"
)

type stateModel struct {
	Provider      draftField[string]
	ID            draftField[string]
	Name          string
	ContextWindow int
}

func (m stateModel) info() view.ModelInfo {
	return view.ModelInfo{Provider: m.Provider.value, ID: m.ID.value, Name: m.Name, ContextWindow: m.ContextWindow}
}

type runState struct {
	SessionID     draftField[string]
	Model         draftField[stateModel]
	ThinkingLevel draftField[*string]
	session.NativeActivity
}

func (st runState) canDispatch() error {
	if !st.Valid() {
		return errors.New("unknown Pi activity")
	}
	if st.ThinkingLevel.value == nil {
		return errors.New("unknown Pi thinking level")
	}
	if !st.Idle() {
		return driver.ErrBusy
	}
	return nil
}

func (b *binding) runState(ctx context.Context) (runState, error) {
	var st runState
	raw, err := b.guard.state(ctx)
	if err != nil {
		return st, err
	}
	if json.Unmarshal(raw, &st) != nil || st.Model.value.ID.value == "" || st.Model.value.Provider.value == "" {
		return st, errors.New("invalid Pi model state")
	}
	return st, nil
}
func (b *binding) levels(ctx context.Context) ([]string, error) {
	raw, err := rpcThinkingLevels().Write(ctx, b.c)
	if err != nil {
		return nil, err
	}
	var resp struct{ Levels []string }
	if json.Unmarshal(raw, &resp) != nil || resp.Levels == nil {
		return nil, errors.New("invalid Pi thinking levels")
	}
	return resp.Levels, nil
}

func (b *binding) modelRows(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	raw, err := rpcModels().Write(ctx, b.c)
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
		info := view.ModelInfo{Provider: m.Provider, ID: m.ID, Name: m.Name, ContextWindow: m.ContextWindow}
		if display != nil {
			display.Models = append(display.Models, info)
		}
		if len(scope) > 0 && !matchesEnabledModel(info, scope) {
			continue
		}
		out = append(out, driver.RouteModel{Model: driver.Model{ID: m.ID, Provider: m.Provider, Name: m.Name}, Images: slices.Contains(m.Input, "image"), Thinking: m.SupportedThinkingLevels()})
	}
	if display != nil && len(scope) > 0 {
		display.Scoped = ConfiguredModels(display.Models, scope)
	}
	return out, nil
}

type catalogModelKey struct{}

// CatalogContext identifies the row for Pi's current thinking levels without
// querying session state. Mutations must still prove identity and selection.
func (d *Driver) CatalogContext(ctx context.Context, current driver.Model) context.Context {
	if !d.cfg.FileAliases {
		return ctx
	}
	return context.WithValue(ctx, catalogModelKey{}, current)
}

func (b *binding) LiveModels(ctx context.Context, display *driver.ModelList) ([]driver.RouteModel, error) {
	current, ok := ctx.Value(catalogModelKey{}).(driver.Model)
	if !ok {
		st, err := b.runState(ctx)
		if err != nil {
			return nil, safeBindingError(err)
		}
		current = driver.Model{Provider: st.Model.value.Provider.value, ID: st.Model.value.ID.value}
	}
	rows, err := b.modelRows(ctx, display)
	if err != nil {
		return nil, safeBindingError(err)
	}
	for n, m := range rows {
		if m.ID == current.ID && m.Provider == current.Provider {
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

func validateModelInput(rows []driver.RouteModel, in driver.Input) error {
	n := slices.IndexFunc(rows, func(m driver.RouteModel) bool { return in.Model == m.ID && in.Provider == m.Provider })
	if n < 0 || in.Speed != "" {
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
	return nil
}

// Steering is read-only: check the live selection, not the ability to set it.
// Unspecified defaults impose no additional constraint on the running route.
func (b *binding) prepareSteer(ctx context.Context, in driver.Input) error {
	var rows []driver.RouteModel
	if len(in.Images) > 0 {
		var err error
		rows, err = b.modelRows(ctx, nil)
		if err != nil {
			return err
		}
	}
	actual, err := b.runState(ctx)
	if err != nil {
		return err
	}
	if !actual.Valid() {
		return driver.ErrUnavailable
	}
	if !actual.CanSteer() {
		return driver.ErrBusy
	}
	model := actual.Model.value.info()
	if in.Provider != "" && in.Provider != model.Provider || in.Model != "" && in.Model != model.ID ||
		actual.ThinkingLevel.value == nil || in.Thinking != "" && in.Thinking != *actual.ThinkingLevel.value {
		return driver.ErrSettingsUnconfirmed
	}
	if len(in.Images) > 0 {
		in.Provider, in.Model = model.Provider, model.ID
		if err := validateModelInput(rows, in); err != nil {
			return err
		}
	}
	_, err = b.promptStamp(ctx, true)
	return err
}

// Fail before the prompt write, even if an earlier setting change succeeded.
// Setter ACKs alone do not prove Pi actually selected the requested target.
func (b *binding) prepareRoute(ctx context.Context, in driver.Input) error {
	if in.Intent == "steer" {
		return b.prepareSteer(ctx, in)
	}
	if in.Model == "" || in.Provider == "" {
		return errors.New("Pi route requires provider and model")
	}
	before, err := b.runState(ctx)
	if err != nil {
		return err
	}
	if err := before.canDispatch(); err != nil {
		return err
	}
	changed := before.Model.value.ID.value != in.Model || before.Model.value.Provider.value != in.Provider
	rows, err := b.modelRows(ctx, nil)
	if err != nil {
		return err
	}
	if err := validateModelInput(rows, in); err != nil {
		return err
	}
	// The catalog reply can overtake a native start even if get_state said idle.
	if _, err := b.activityStamp(ctx); err != nil {
		return err
	}
	if changed {
		if _, err = rpcSetModel(in.Provider, in.Model).Write(ctx, b.c); err != nil {
			return err
		}
		before, err = b.runState(ctx)
		if err != nil {
			return err
		}
		if err := before.canDispatch(); err != nil {
			return err
		}
		if before.Model.value.ID.value != in.Model || before.Model.value.Provider.value != in.Provider {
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
		if *before.ThinkingLevel.value != in.Thinking {
			changed = true
			if _, err = rpcSetThinking(in.Thinking).Write(ctx, b.c); err != nil {
				return err
			}
		}
	}
	var actual runState
	// Only routed settings certification needs a bracketed post-setter read.
	if changed && in.ConfirmSettings != nil && b.d.cfg.FileAliases {
		actual, err = b.nextState(ctx)
		if errors.Is(err, driver.ErrHistory) || errors.Is(err, driver.ErrNotFound) {
			return err
		}
		if err != nil {
			return driver.ErrSettingsUnconfirmed
		}
	} else {
		actual, err = b.runState(ctx)
		if err != nil {
			return err
		}
	}
	if actual.Model.value.ID.value != in.Model || actual.Model.value.Provider.value != in.Provider || actual.ThinkingLevel.value == nil ||
		in.Thinking != "" && *actual.ThinkingLevel.value != in.Thinking {
		return driver.ErrSettingsUnconfirmed
	}
	if err := actual.canDispatch(); err != nil {
		return err
	}
	if _, err := b.activityStamp(ctx); err != nil {
		return err
	}
	if in.ConfirmSettings != nil {
		if err := in.ConfirmSettings(ctx, *actual.ThinkingLevel.value); err != nil {
			return err
		}
	}
	// Sequence the readback before the prompt, not after its (possibly
	// turn-long) acknowledgement. Only the pump assigns event numbers.
	select {
	case b.settings <- settingsDisplay(actual.Model.value.info(), actual.ThinkingLevel.value):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-b.done:
		return driver.ErrClosed
	case <-b.joined:
		return driver.ErrClosed
	}
}
