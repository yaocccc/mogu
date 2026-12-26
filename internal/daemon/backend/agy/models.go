package agy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	providerName         = "antigravity"
	modelsFreshTTL       = 5 * time.Minute
	modelsStaleTTL       = 30 * time.Minute
	modelsRefreshTimeout = 10 * time.Second
	modelsWaitDelay      = time.Second
	maxModelsOutputSize  = 4 << 20
)

type limitedBuffer struct {
	buf        bytes.Buffer
	max        int
	overflow   bool
	onOverflow func()
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	rem := l.max - l.buf.Len()
	if len(p) > rem {
		if rem > 0 {
			l.buf.Write(p[:rem])
		}
		if !l.overflow {
			l.overflow = true
			if l.onOverflow != nil {
				l.onOverflow()
			}
		}
		return len(p), nil
	}
	l.buf.Write(p)
	return len(p), nil
}

var thoughtOrder = []string{"none", "low", "medium", "high", "xhigh", "max"}

var thoughtNameSuffixes = map[string]string{
	"none":   "none",
	"low":    "low",
	"medium": "medium",
	"high":   "high",
	"xhigh":  "xhigh",
	"extra":  "xhigh",
	"max":    "max",
}

func canonicalThoughtOrder(levels []string) []string {
	if len(levels) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var ordered []string
	for _, lv := range thoughtOrder {
		if slices.Contains(levels, lv) && !seen[lv] {
			seen[lv] = true
			ordered = append(ordered, lv)
		}
	}
	for _, lv := range levels {
		if lv != "" && !seen[lv] {
			seen[lv] = true
			ordered = append(ordered, lv)
		}
	}
	return ordered
}

// splitEffortModel splits a combined model entry like
// ("gemini-4-neon-high", "Gemini 4 Neon (High)") into ("gemini-4-neon",
// "Gemini 4 Neon", "high") ONLY when both the ID suffix and parenthetical
// display label match a known effort level.
func splitEffortModel(id, name string) (baseID, baseName, level string, matched bool) {
	id = strings.TrimSpace(id)
	name = strings.TrimSpace(name)
	open := strings.LastIndexByte(name, '(')
	if open <= 0 || !strings.HasSuffix(name, ")") {
		return id, name, "", false
	}
	label := strings.ToLower(strings.TrimSpace(name[open+1 : len(name)-1]))
	lv, ok := thoughtNameSuffixes[label]
	if !ok {
		return id, name, "", false
	}
	suffix := "-" + lv
	if !strings.HasSuffix(strings.ToLower(id), suffix) || len(id) <= len(suffix) {
		return id, name, "", false
	}
	return id[:len(id)-len(suffix)], strings.TrimSpace(name[:open]), lv, true
}

var alignedModelRow = regexp.MustCompile(`^([a-z][a-z0-9]*(?:-[a-z0-9]+(?:\.[0-9]+)*)+) {2,}(\S.*)$`)

// parseModelsOutput parses tab-separated or space-aligned `agy models` rows.
func parseModelsOutput(stdout []byte, preferredModel string) ([]driver.RouteModel, error) {
	type entry struct {
		id       string
		name     string
		thinking []string
	}
	var order []string
	byID := map[string]*entry{}
	for _, raw := range strings.Split(string(stdout), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		id, name, ok := strings.Cut(line, "\t")
		if !ok {
			match := alignedModelRow.FindStringSubmatch(line)
			if match == nil {
				continue
			}
			id, name = match[1], match[2]
		}
		id = strings.TrimSpace(store.Sanitize(id, 256))
		name = strings.TrimSpace(store.Sanitize(name, 256))
		if id == "" {
			continue
		}
		if name == "" {
			name = id
		}
		baseID, baseName, lv, matched := splitEffortModel(id, name)
		e, exists := byID[baseID]
		if !exists {
			e = &entry{id: baseID, name: baseName}
			byID[baseID] = e
			order = append(order, baseID)
		}
		if matched && !slices.Contains(e.thinking, lv) {
			e.thinking = append(e.thinking, lv)
		}
	}
	if len(order) == 0 {
		return nil, errors.New("agy models returned no models")
	}

	rows := make([]driver.RouteModel, 0, len(order))
	for _, id := range order {
		e := byID[id]
		rows = append(rows, driver.RouteModel{
			Model: driver.Model{
				Provider: providerName,
				ID:       e.id,
				Name:     e.name,
			},
			Images:   true,
			Thinking: canonicalThoughtOrder(e.thinking),
		})
	}
	applyPreferredModel(rows, preferredModel)
	return rows, nil
}

func applyPreferredModel(rows []driver.RouteModel, preferredModel string) {
	preferred := strings.TrimSpace(preferredModel)
	if preferred == "" {
		return
	}
	for i := range rows {
		if strings.EqualFold(rows[i].ID, preferred) || strings.EqualFold(rows[i].Name, preferred) {
			rows[i].Default = true
			return
		}
	}
}

func sameFileStat(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && a.Mode() == b.Mode()
}

func readPreferredModel(root string) (string, os.FileInfo, error) {
	data, info, err := fsutil.ReadRootFile(root, "settings.json", 1<<20, fsutil.RequireOwned)
	if err != nil {
		return "", nil, err
	}
	var cfg struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(data, &cfg) != nil {
		return "", info, nil
	}
	return strings.TrimSpace(store.Sanitize(cfg.Model, 256)), info, nil
}

func (d *Driver) preferredModel() string {
	root := d.store.Scope().Root()
	path := filepath.Join(root, "settings.json")
	info, err := os.Lstat(path)

	d.modelsMu.Lock()
	if os.IsNotExist(err) {
		d.prefChecked, d.prefMissing, d.prefInfo, d.prefModel = true, true, nil, ""
		d.modelsMu.Unlock()
		return ""
	}
	if err == nil && d.prefChecked && !d.prefMissing && sameFileStat(info, d.prefInfo) {
		pref := d.prefModel
		d.modelsMu.Unlock()
		return pref
	}
	d.modelsMu.Unlock()

	pref, readInfo, readErr := readPreferredModel(root)
	d.modelsMu.Lock()
	switch {
	case readErr == nil:
		d.prefChecked, d.prefMissing, d.prefInfo, d.prefModel = true, false, readInfo, pref
	case os.IsNotExist(readErr):
		d.prefChecked, d.prefMissing, d.prefInfo, d.prefModel = true, true, nil, ""
	default:
		d.prefChecked, d.prefMissing, d.prefInfo, d.prefModel = false, false, nil, ""
	}
	d.modelsMu.Unlock()
	return pref
}

func cloneRouteModels(in []driver.RouteModel) []driver.RouteModel {
	if in == nil {
		return nil
	}
	out := slices.Clone(in)
	for i := range out {
		out[i].Thinking = slices.Clone(out[i].Thinking)
		out[i].SpeedTiers = maps.Clone(out[i].SpeedTiers)
	}
	return out
}

type modelsFlight struct {
	done       chan struct{}
	cancel     context.CancelFunc
	background bool
	waiters    int
	rows       []driver.RouteModel
	err        error
}

func (d *Driver) execModels(ctx context.Context) ([]driver.RouteModel, error) {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	cmd := exec.CommandContext(runCtx, d.bin, "models")
	if err := procutil.SetGroupCancel(cmd, modelsWaitDelay); err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrUnavailable, err)
	}
	cmd.Env = d.commandEnv()
	stdout := &limitedBuffer{max: maxModelsOutputSize, onOverflow: cancelRun}
	cmd.Stdout = stdout
	// Leave Stdin and Stderr nil so os/exec connects them directly to os.DevNull.
	err := cmd.Run()
	if d.closeCtx.Err() != nil {
		return nil, driver.ErrClosed
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if stdout.overflow {
		return nil, fmt.Errorf("%w: agy models output too large", driver.ErrUnavailable)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: agy models failed", driver.ErrUnavailable)
	}
	rows, err := parseModelsOutput(stdout.buf.Bytes(), "")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", driver.ErrUnavailable, err)
	}
	return rows, nil
}

func (d *Driver) startModelsFlightLocked(background bool) *modelsFlight {
	var runCtx context.Context
	var cancel context.CancelFunc
	if background {
		runCtx, cancel = context.WithTimeout(d.closeCtx, modelsRefreshTimeout)
	} else {
		runCtx, cancel = context.WithCancel(d.closeCtx)
	}
	f := &modelsFlight{
		done:       make(chan struct{}),
		cancel:     cancel,
		background: background,
	}
	d.modelsFlight = f
	d.bgWG.Add(1)
	go func() {
		defer d.bgWG.Done()
		defer cancel()
		rows, err := d.execModels(runCtx)
		d.modelsMu.Lock()
		if err == nil {
			d.cachedModels = cloneRouteModels(rows)
			d.cachedModelsAt = time.Now()
			f.rows = rows
		} else {
			f.err = err
		}
		if d.modelsFlight == f {
			d.modelsFlight = nil
		}
		close(f.done)
		d.modelsMu.Unlock()
	}()
	return f
}

func (d *Driver) runModelsCommand(ctx context.Context) ([]driver.RouteModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := d.store.Scope().Verify(); err != nil {
		return nil, err
	}

	d.modelsMu.Lock()
	if len(d.cachedModels) > 0 {
		age := time.Since(d.cachedModelsAt)
		if age < modelsFreshTTL {
			rows := cloneRouteModels(d.cachedModels)
			d.modelsMu.Unlock()
			applyPreferredModel(rows, d.preferredModel())
			return rows, nil
		}
		if age < modelsStaleTTL {
			rows := cloneRouteModels(d.cachedModels)
			if !d.modelsClosed && d.modelsFlight == nil {
				d.startModelsFlightLocked(true)
			}
			d.modelsMu.Unlock()
			applyPreferredModel(rows, d.preferredModel())
			return rows, nil
		}
	}
	if d.modelsClosed {
		d.modelsMu.Unlock()
		return nil, driver.ErrClosed
	}
	f := d.modelsFlight
	if f == nil {
		f = d.startModelsFlightLocked(false)
	}
	f.waiters++
	d.modelsMu.Unlock()

	select {
	case <-f.done:
		if f.err != nil {
			return nil, f.err
		}
		rows := cloneRouteModels(f.rows)
		applyPreferredModel(rows, d.preferredModel())
		return rows, nil
	case <-ctx.Done():
		d.modelsMu.Lock()
		f.waiters--
		if !f.background && f.waiters == 0 {
			if d.modelsFlight == f {
				d.modelsFlight = nil
			}
			f.cancel()
		}
		d.modelsMu.Unlock()
		return nil, ctx.Err()
	}
}

type configOption struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Category     string `json:"category"`
	CurrentValue string `json:"currentValue"`
	Options      []struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	} `json:"options"`
}

type legacyModelEntry struct {
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

type configState struct {
	mu            sync.RWMutex
	models        []selectOpt
	currentModel  string
	currentThink  string
	perModelThink map[string][]string
	unconfirmed   bool
	appliedSeq    uint64
}

type selectOpt struct {
	value string
	name  string
}

func newConfigState() *configState {
	return &configState{perModelThink: map[string][]string{}, unconfirmed: true}
}

func (cs *configState) invalidate() {
	cs.mu.Lock()
	cs.unconfirmed = true
	cs.mu.Unlock()
}

func (cs *configState) applied() uint64 {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.appliedSeq
}

func (cs *configState) applySessionResult(raw json.RawMessage, seq uint64) {
	var body struct {
		ConfigOptions []configOption `json:"configOptions"`
		Models        *struct {
			AvailableModels []legacyModelEntry `json:"availableModels"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	if seq > cs.appliedSeq {
		cs.appliedSeq = seq
	}
	if body.Models != nil {
		for _, m := range body.Models.AvailableModels {
			id := strings.TrimSpace(store.Sanitize(m.ModelID, 256))
			name := strings.TrimSpace(store.Sanitize(m.Name, 256))
			baseID, _, lv, ok := splitEffortModel(id, name)
			if ok {
				if !slices.Contains(cs.perModelThink[baseID], lv) {
					cs.perModelThink[baseID] = append(cs.perModelThink[baseID], lv)
				}
			}
		}
		for k, v := range cs.perModelThink {
			cs.perModelThink[k] = canonicalThoughtOrder(v)
		}
	}
	cs.applyOptionsLocked(body.ConfigOptions, "")
}

func (cs *configState) applyConfigOptions(opts []configOption, seq uint64, requireID string) bool {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	// A reply follows the notification at its afterSeq, but precedes the
	// next one. Either handler can reach this lock first.
	if seq < cs.appliedSeq || (seq == cs.appliedSeq && requireID == "") {
		return false
	}
	cs.appliedSeq = seq
	cs.applyOptionsLocked(opts, requireID)
	return !cs.unconfirmed
}

func (cs *configState) applyOptionsLocked(opts []configOption, requireID string) {
	cs.currentThink = ""
	var sawModel, sawThought bool
	var levels []string
	for _, opt := range opts {
		id := strings.TrimSpace(store.Sanitize(opt.ID, 128))
		cat := strings.TrimSpace(store.Sanitize(opt.Category, 128))
		switch {
		case id == "model" || cat == "model":
			sawModel = true
			cs.currentModel = strings.TrimSpace(store.Sanitize(opt.CurrentValue, 256))
			cs.models = make([]selectOpt, 0, len(opt.Options))
			for _, o := range opt.Options {
				v := strings.TrimSpace(store.Sanitize(o.Value, 256))
				if v == "" {
					continue
				}
				n := strings.TrimSpace(store.Sanitize(o.Name, 256))
				if n == "" {
					n = v
				}
				cs.models = append(cs.models, selectOpt{value: v, name: n})
			}
		case id == "thought_level" || cat == "thought_level":
			sawThought = true
			cs.currentThink = strings.TrimSpace(store.Sanitize(opt.CurrentValue, 64))
			levels = make([]string, 0, len(opt.Options))
			for _, o := range opt.Options {
				if v := strings.TrimSpace(store.Sanitize(o.Value, 64)); v != "" {
					levels = append(levels, v)
				}
			}
		}
	}
	// A snapshot supersedes earlier notifications. Never pair its thought
	// level with a model retained from a superseded snapshot.
	cs.unconfirmed = !sawModel || cs.currentModel == "" || (requireID == "thought_level" && !sawThought) ||
		(sawThought && cs.currentThink == "")
	if !cs.unconfirmed {
		cs.perModelThink[cs.currentModel] = canonicalThoughtOrder(levels)
	}
}

func (cs *configState) current() (modelID, modelName, thinking string, thoughtLevels []string, unconfirmed bool) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	name := cs.currentModel
	for _, m := range cs.models {
		if m.value == cs.currentModel && m.name != "" {
			name = m.name
			break
		}
	}
	if !cs.unconfirmed {
		thoughtLevels = slices.Clone(cs.perModelThink[cs.currentModel])
	}
	return cs.currentModel, name, cs.currentThink, thoughtLevels, cs.unconfirmed
}

func (cs *configState) hasModel(id string) bool {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	for _, m := range cs.models {
		if m.value == id {
			return true
		}
	}
	return false
}

func (cs *configState) liveModels(images bool) ([]driver.RouteModel, error) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if len(cs.models) == 0 {
		return nil, errors.New("agy live configOptions has no models")
	}
	out := make([]driver.RouteModel, 0, len(cs.models))
	for _, m := range cs.models {
		out = append(out, driver.RouteModel{
			Model: driver.Model{
				Provider: providerName,
				ID:       m.value,
				Name:     m.name,
			},
			Default:  !cs.unconfirmed && m.value == cs.currentModel,
			Images:   images,
			Thinking: slices.Clone(cs.perModelThink[m.value]),
		})
	}
	return out, nil
}
