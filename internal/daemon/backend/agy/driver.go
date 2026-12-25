package agy

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Config configures one Antigravity CLI backend instance.
type Config struct {
	Bin  string
	Root string
	Args []string
}

// Driver implements Mogu's read-only store and single-writer ACP execution
// adapter for Google Antigravity CLI (`agy`).
type Driver struct {
	bin    string
	args   []string
	store  *store.Store
	titles driver.TitleCache

	toolHookEnabled bool

	closeCtx    context.Context
	closeCancel context.CancelFunc
	bgWG        sync.WaitGroup

	modelsMu       sync.Mutex
	modelsClosed   bool
	modelsFlight   *modelsFlight
	cachedModels   []driver.RouteModel
	cachedModelsAt time.Time
	prefChecked    bool
	prefMissing    bool
	prefInfo       os.FileInfo
	prefModel      string

	writersMu sync.Mutex
	writers   map[string]bool
	fenced    map[string]bool
}

// New validates configuration and pins the Antigravity CLI native storage root.
// It never launches a subprocess or mutates the filesystem.
func New(cfg Config) (*Driver, error) {
	args, err := StartupArgs(cfg.Args)
	if err != nil {
		return nil, err
	}
	scope, err := store.NewScope(cfg.Root)
	if err != nil {
		return nil, err
	}
	closeCtx, closeCancel := context.WithCancel(context.Background())
	d := &Driver{
		bin:         cmp.Or(cfg.Bin, "agy"),
		args:        args,
		store:       store.New(scope),
		closeCtx:    closeCtx,
		closeCancel: closeCancel,
		writers:     map[string]bool{},
		fenced:      map[string]bool{},
	}
	geminiDir, _ := d.acpStorageArgs()
	d.toolHookEnabled = detectToolHook(geminiDir)
	return d, nil
}

// Close stops any in-flight background model refresh and waits for its
// subprocess group to exit.
func (d *Driver) Close() error {
	d.modelsMu.Lock()
	d.modelsClosed = true
	if f := d.modelsFlight; f != nil {
		f.cancel()
		d.modelsFlight = nil
	}
	d.modelsMu.Unlock()
	d.closeCancel()
	d.bgWG.Wait()
	return nil
}

func (d *Driver) Namespace() string { return d.store.Scope().Namespace() }

func (d *Driver) DiscoveryFingerprint(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if err := d.store.Scope().Verify(); err != nil {
		return "", err
	}
	return d.store.Scope().Namespace(), nil
}

func (d *Driver) Models(ctx context.Context, _ string) ([]driver.RouteModel, error) {
	return d.runModelsCommand(ctx)
}

func (d *Driver) Discover(ctx context.Context, cursor string) (driver.Page, error) {
	return d.store.Discover(ctx, cursor)
}

func (d *Driver) NewMetadataWalk() func(context.Context, func(driver.Metadata, int64, *driver.NativeKey) error) error {
	return d.store.NewMetadataWalk(d.titles.Forget)
}

func (d *Driver) ProbeMetadata(ctx context.Context, key driver.NativeKey) error {
	return d.store.ProbeMetadata(ctx, key)
}

func (d *Driver) ReadHistory(ctx context.Context, key driver.NativeKey, span driver.Span) (driver.History, error) {
	return d.store.ReadHistory(ctx, key, span)
}

func (d *Driver) ReadProjectedSpan(ctx context.Context, key driver.NativeKey, span driver.Span, prep session.SnapshotPreparation) (session.ProjectedSpan, error) {
	return d.store.ReadProjectedSpan(ctx, key, span, prep)
}

func (d *Driver) ReadTitles(ctx context.Context, reqs []driver.TitleRequest) map[driver.NativeKey]driver.Title {
	if ctx.Err() != nil || len(reqs) == 0 || d.store.Scope().Verify() != nil {
		return nil
	}
	scope := d.store.Scope()
	requests := make(map[driver.NativeKey]driver.TitleRequest, len(reqs))
	for _, req := range reqs {
		if !scope.Owns(req.Key) {
			continue
		}
		if req.CWD != "" {
			req.CWD = filepath.Clean(req.CWD)
		}
		if prev, seen := requests[req.Key]; seen {
			if prev.CWD != req.CWD {
				requests[req.Key] = driver.TitleRequest{} // ambiguous; never re-add
			}
			continue
		}
		requests[req.Key] = req
	}

	found := make(map[driver.NativeKey]driver.Title, len(requests))
	var missing []driver.TitleRequest
	for _, req := range requests {
		if req.Key.ID == "" {
			continue
		}
		if t, ok := d.titles.Get(req, req.Modified, 0); ok {
			found[req.Key] = t
			continue
		}
		missing = append(missing, req)
	}
	if len(missing) == 0 {
		return found
	}
	fetched := d.store.ReadTitles(ctx, missing)
	for _, req := range missing {
		if title, ok := fetched[req.Key]; ok {
			found[req.Key] = title
			d.titles.Put(req, req.Modified, 0, title)
		}
	}
	return found
}

// Only verified local conversations populate this instance's cache. The indexed
// list path matches the full native key, working directory and catalog activity.
func (d *Driver) CachedTitle(req driver.TitleRequest) (driver.Title, bool) {
	if !d.store.Scope().Owns(req.Key) {
		return driver.Title{}, false
	}
	if req.CWD != "" {
		req.CWD = filepath.Clean(req.CWD)
	}
	return d.titles.Cached(req)
}

func (d *Driver) acquireWriter(id string) error {
	d.writersMu.Lock()
	defer d.writersMu.Unlock()
	if d.fenced[id] {
		return driver.ErrUnavailable
	}
	if d.writers[id] {
		return driver.ErrBusy
	}
	d.writers[id] = true
	return nil
}

func (d *Driver) releaseWriter(id string) {
	d.writersMu.Lock()
	delete(d.writers, id)
	d.writersMu.Unlock()
}

func (d *Driver) fenceWriter(id string) {
	d.writersMu.Lock()
	delete(d.writers, id)
	d.fenced[id] = true
	d.writersMu.Unlock()
}

// commandEnv prepares the subprocess environment. When the configured root uses
// the standard `<home>/.gemini/antigravity-cli` layout, HOME is aligned to
// `<home>` so `agy models` (which lacks `--gemini-dir`/`--app-data-dir`) reads
// the configured instance's root cleanly.
func (d *Driver) commandEnv() []string {
	env := setEnvVar(os.Environ(), "AGY_CLI_DISABLE_AUTO_UPDATE", "true")
	root := d.store.Scope().Root()
	parent := filepath.Dir(root)
	if filepath.Base(root) == "antigravity-cli" && filepath.Base(parent) == ".gemini" {
		customHome := filepath.Dir(parent)
		if customHome != "" && customHome != string(filepath.Separator) {
			env = setEnvVar(env, "HOME", customHome)
		}
	}
	return env
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	out := slices.Clone(env)
	for i, kv := range out {
		if strings.HasPrefix(kv, prefix) {
			out[i] = prefix + val
			return out
		}
	}
	return append(out, prefix+val)
}

func (d *Driver) acpStorageArgs() (geminiDir, appDataDir string) {
	root := d.store.Scope().Root()
	return filepath.Dir(root), filepath.Base(root)
}

// Open launches one dedicated `agy acp` writer process and either creates a new
// native session (`session/new`) or resumes an existing one (`session/resume`).
func (d *Driver) Open(ctx context.Context, req driver.OpenRequest) (driver.Binding, error) {
	if err := ctx.Err(); err != nil {
		if req.Resume == nil {
			return nil, errors.Join(driver.ErrCreateNotWritten, err)
		}
		return nil, err
	}
	if err := d.store.Scope().Verify(); err != nil {
		if req.Resume == nil {
			return nil, errors.Join(driver.ErrCreateNotWritten, err)
		}
		return nil, err
	}
	if !filepath.IsAbs(req.CWD) || strings.ContainsRune(req.CWD, 0) {
		err := errors.New("agy requires an absolute working directory")
		if req.Resume == nil {
			return nil, errors.Join(driver.ErrCreateNotWritten, err)
		}
		return nil, err
	}

	creating := req.Resume == nil
	var resumeID string
	var initialName string
	if !creating {
		var verifyErr error
		initialName, verifyErr = d.store.VerifySession(ctx, *req.Resume, req.CWD)
		if verifyErr != nil {
			return nil, verifyErr
		}
		resumeID = req.Resume.ID
		if err := d.acquireWriter(resumeID); err != nil {
			return nil, err
		}
	}

	releaseResume := func() {
		if resumeID != "" {
			d.releaseWriter(resumeID)
			resumeID = ""
		}
	}

	geminiDir, appDataDir := d.acpStorageArgs()
	var disabled string
	if d.ToolHookEnabled() {
		disabled = strings.Join(req.DisabledTools, ",")
	}
	c, err := startClient(ctx, clientConfig{
		Bin:        d.bin,
		Dir:        req.CWD,
		ExtraArgs:  d.args,
		GeminiDir:  geminiDir,
		AppDataDir: appDataDir,
		Env:        setEnvVar(d.commandEnv(), disabledToolsEnv, disabled),
	})
	if err != nil {
		releaseResume()
		if creating {
			return nil, errors.Join(driver.ErrCreateNotWritten, err)
		}
		return nil, err
	}

	closeClient := func() {
		if closeErr := c.Close(); closeErr != nil && resumeID != "" {
			d.fenceWriter(resumeID)
			resumeID = ""
			return
		}
		releaseResume()
	}

	var rawRes json.RawMessage
	var sessionSeq uint64
	var sessionID string
	if creating {
		st, seq, callErr := callWithOptionalAPIKeyAuth(ctx, c, "session/new", map[string]any{
			"cwd":        req.CWD,
			"mcpServers": []any{},
		}, &rawRes)
		sessionSeq = seq
		if callErr != nil {
			closeClient()
			if st == writeNone || isPreExecRemoteError(callErr) {
				return nil, errors.Join(driver.ErrCreateNotWritten, mapOpenError(callErr))
			}
			return nil, mapOpenError(callErr)
		}
		var created struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(rawRes, &created) != nil || !store.ValidID(created.SessionID) {
			closeClient()
			return nil, fmt.Errorf("%w: invalid sessionId in session/new response", errProtocol)
		}
		sessionID = created.SessionID
		if err := d.acquireWriter(sessionID); err != nil {
			_ = c.Close()
			return nil, err
		}
		resumeID = sessionID // track slot for cleanup if initial settings fail
	} else {
		if !c.caps.resume {
			closeClient()
			return nil, fmt.Errorf("%w: agy acp does not advertise session/resume", driver.ErrUnavailable)
		}
		_, seq, callErr := callWithOptionalAPIKeyAuth(ctx, c, "session/resume", map[string]any{
			"sessionId":  resumeID,
			"cwd":        req.CWD,
			"mcpServers": []any{},
		}, &rawRes)
		sessionSeq = seq
		if callErr != nil {
			closeClient()
			return nil, mapOpenError(callErr)
		}
		var resumed struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(rawRes, &resumed) == nil && resumed.SessionID != "" && resumed.SessionID != resumeID {
			closeClient()
			return nil, fmt.Errorf("%w: session/resume returned mismatched sessionId", driver.ErrHistory)
		}
		sessionID = resumeID
	}

	key, err := d.store.Scope().Key(sessionID)
	if err != nil {
		closeClient()
		return nil, err
	}

	b := newBinding(d, c, driver.Source{Key: key, Epoch: req.Epoch}, sessionID, rawRes, sessionSeq)

	// Apply explicit initial settings on creation before publishing the binding.
	// Never wrap ErrCreateNotWritten here because session/new already succeeded,
	// and suppress pre-IdentityReady StateUpdated emission.
	if creating && (req.InitialModel.ID != "" || req.InitialModel.Provider != "" || req.InitialThinking != "") {
		if _, _, err := b.applySettings(ctx, req.InitialModel.Provider, req.InitialModel.ID, req.InitialThinking, false); err != nil {
			_ = b.Close()
			return nil, err
		}
	}

	b.start(initialName)
	return b, nil
}

// callWithOptionalAPIKeyAuth sends method and, ONLY on JSON-RPC -32000 when
// GEMINI_API_KEY is explicitly present in the environment and advertised by
// the agent, executes non-interactive `authenticate("gemini-api-key")` once
// and retries. Interactive login methods (oauth-personal, terminal-login) are
// never invoked.
func callWithOptionalAPIKeyAuth(ctx context.Context, c *client, method string, params any, out any) (writeStatus, uint64, error) {
	st, seq, err := c.CallSeq(ctx, method, params, out)
	if err == nil {
		return st, seq, nil
	}
	var re *remoteError
	if !errors.As(err, &re) || re.Code != -32000 {
		return st, seq, err
	}
	if strings.TrimSpace(os.Getenv("GEMINI_API_KEY")) == "" || !c.hasAuthMethod("gemini-api-key") {
		return st, seq, errors.Join(errAuthRequired, err)
	}
	if _, authErr := c.Call(ctx, "authenticate", map[string]string{"methodId": "gemini-api-key"}, nil); authErr != nil {
		return writeNone, 0, errors.Join(errAuthRequired, authErr)
	}
	return c.CallSeq(ctx, method, params, out)
}

func isPreExecRemoteError(err error) bool {
	var re *remoteError
	if !errors.As(err, &re) {
		return false
	}
	return re.Code == -32000 || re.Code == -32002 || re.Code == -32601 || re.Code == -32602
}

func mapOpenError(err error) error {
	var re *remoteError
	if errors.As(err, &re) {
		switch re.Code {
		case -32002:
			return driver.ErrNotFound
		case -32000:
			return fmt.Errorf("%w: agy authentication required (run agy login)", driver.ErrUnavailable)
		case -32601:
			return fmt.Errorf("%w: agy acp method unsupported", driver.ErrUnavailable)
		}
	}
	return err
}
