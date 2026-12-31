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

	closeTimeout time.Duration // zero uses the transport's default
	closeCtx     context.Context
	closeCancel  context.CancelFunc
	bgWG         sync.WaitGroup

	modelsMu       sync.Mutex
	modelsClosed   bool
	modelsFlight   *modelsFlight
	cachedModels   []driver.RouteModel
	cachedModelsAt time.Time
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
	}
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
	requests := d.store.DedupeTitleRequests(reqs)
	found := make(map[driver.NativeKey]driver.Title, len(requests))
	var missing []driver.TitleRequest
	for _, req := range requests {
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
	return d.store.AcquireWriter(id)
}

func (d *Driver) releaseWriter(id string) {
	d.store.FinishWriter(id, false)
}

func (d *Driver) fenceWriter(id string) {
	d.store.FinishWriter(id, true)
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
		if !d.store.Scope().Owns(*req.Resume) {
			return nil, store.ErrOwnership
		}
		// Verify inside the slot: a concurrent clean must not invalidate
		// an already verified resume before it acquires its writer.
		resumeID = req.Resume.ID
		if err := d.acquireWriter(resumeID); err != nil {
			return nil, err
		}
		var verifyErr error
		initialName, verifyErr = d.store.VerifySession(ctx, *req.Resume, req.CWD)
		if verifyErr != nil {
			d.releaseWriter(resumeID)
			return nil, verifyErr
		}
	}

	geminiDir, appDataDir := d.acpStorageArgs()
	var disabled string
	if len(req.DisabledTools) > 0 && d.ToolHookEnabled() {
		disabled = strings.Join(req.DisabledTools, ",")
	}
	c, err := startClient(ctx, clientConfig{
		Bin:          d.bin,
		Dir:          req.CWD,
		CloseTimeout: d.closeTimeout,
		ExtraArgs:    d.args,
		GeminiDir:    geminiDir,
		AppDataDir:   appDataDir,
		Env:          setEnvVar(d.commandEnv(), disabledToolsEnv, disabled),
	})
	if err != nil {
		if resumeID != "" {
			d.releaseWriter(resumeID)
		}
		if creating {
			return nil, errors.Join(driver.ErrCreateNotWritten, err)
		}
		return nil, err
	}

	// One owner from process startup through identity verification and
	// initial settings. A failed Open may still owe physical cleanup.
	b := newBinding(d, c, driver.Source{Epoch: req.Epoch}, resumeID)
	if err := b.initializeSession(ctx, req); err != nil {
		if creating && b.sessionUntouched {
			err = errors.Join(driver.ErrCreateNotWritten, err)
		}
		if cleanup := b.Close(); cleanup != nil {
			return b, errors.Join(err, cleanup)
		}
		return nil, err
	}
	b.start(initialName)
	return b, nil
}

// sessionID is the slot we own; src.Key is set only after the native
// response has been validated. A failed negotiation must not send close
// for an unverified session or release someone else's slot.
func (b *binding) initializeSession(ctx context.Context, req driver.OpenRequest) error {
	b.sessionUntouched = true
	if err := b.c.initialize(ctx); err != nil {
		return err
	}
	creating := req.Resume == nil
	method := "session/new"
	params := map[string]any{"cwd": req.CWD, "mcpServers": []any{}}
	if !creating {
		if !b.c.caps.resume {
			return fmt.Errorf("%w: agy acp does not advertise session/resume", driver.ErrUnavailable)
		}
		method = "session/resume"
		params["sessionId"] = b.sessionID
	}
	var rawRes json.RawMessage
	st, sessionSeq, callErr := callWithOptionalAPIKeyAuth(ctx, b.c, method, params, &rawRes)
	b.sessionUntouched = st == writeNone || creating && isPreExecRemoteError(callErr)
	if callErr != nil {
		return mapOpenError(callErr)
	}
	// Resume may omit the ID, but an explicit null, invalid ID or wrong
	// type is not proof of the requested identity.
	var result *struct {
		SessionID json.RawMessage `json:"sessionId"`
	}
	if json.Unmarshal(rawRes, &result) != nil || result == nil {
		return fmt.Errorf("%w: invalid %s response", errProtocol, method)
	}
	var id string
	if creating || result.SessionID != nil {
		if json.Unmarshal(result.SessionID, &id) != nil || !store.ValidID(id) {
			return fmt.Errorf("%w: invalid sessionId in %s response", errProtocol, method)
		}
	}
	if creating {
		if err := b.d.acquireWriter(id); err != nil {
			return err
		}
		b.sessionID = id
	} else if id != "" && id != b.sessionID {
		return fmt.Errorf("%w: session/resume returned mismatched sessionId", driver.ErrHistory)
	}

	key, err := b.d.store.Scope().Key(b.sessionID)
	if err != nil {
		return err
	}
	b.src.Key = key
	b.config.applySessionResult(rawRes, sessionSeq)
	// Creation already succeeded. Do not report ErrCreateNotWritten or
	// emit StateUpdated before the initial IdentityReady.
	if creating && (req.InitialModel.ID != "" || req.InitialModel.Provider != "" || req.InitialThinking != "") {
		_, _, err = b.applySettings(ctx, req.InitialModel.Provider, req.InitialModel.ID, req.InitialThinking, false)
	}
	return err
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
	var retry writeStatus
	if _, authErr := c.Call(ctx, "authenticate", map[string]string{"methodId": "gemini-api-key"}, nil); authErr != nil {
		err = errors.Join(errAuthRequired, authErr)
	} else {
		retry, seq, err = c.CallSeq(ctx, method, params, out)
	}
	// A failed authentication or unwritten retry cannot erase the first
	// resume attempt. Only creation has a pre-execution refusal verdict.
	if method == "session/resume" && retry == writeNone {
		retry = st
	}
	return retry, seq, err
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
