package daemon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

type delayedCatalog struct {
	*drivertest.Fake
	delay time.Duration
}

func (d delayedCatalog) Models(context.Context, string) ([]driver.RouteModel, error) {
	time.Sleep(d.delay) // Intentionally ignore cancellation.
	return []driver.RouteModel{{Model: driver.Model{ID: "one"}}}, nil
}

func TestDraftCatalogDeadlines(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		instance := func(id string, delay time.Duration, remote bool) driver.Instance {
			return driver.Instance{ID: id, Kind: "fake", Health: driver.Ready,
				Capabilities: driver.Capabilities{RemoteModelCatalog: remote},
				Driver:       delayedCatalog{drivertest.New(drivertest.Config{Namespace: id}), delay}}
		}
		for _, tc := range []struct {
			remoteDelay, wantWait time.Duration
			wantRows              int
		}{
			{0, 2 * time.Second, 1},               // A fast remote must not extend a stuck local probe.
			{5 * time.Second, 5 * time.Second, 1}, // A late local result must not join the remote reply.
			{7 * time.Second, 6 * time.Second, 0}, // Even an uncooperative remote is bounded.
		} {
			r, err := driver.NewRegistry(instance("local", 3*time.Second, false), instance("remote", tc.remoteDelay, true))
			require.NoError(t, err)
			s := &Server{backends: r}
			start := time.Now()
			dir, err, _ := s.catalogForTracked(t.Context(), "", "", nil, "", true, nil)
			require.NoError(t, err)
			require.That(t, time.Since(start) == tc.wantWait && len(dir.rows) == tc.wantRows, tc, time.Since(start), dir.rows)
			if tc.wantRows > 0 {
				require.That(t, dir.rows[0].BackendID == "remote", dir.rows)
			}
			// Advance the fake clock through any intentionally late replies.
			time.Sleep(max(3*time.Second, tc.remoteDelay) - tc.wantWait)
			synctest.Wait()
		}
	})
}

func TestSelectedModelProbeDefaultBudgets(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		instance := func(id string, delay time.Duration) driver.Instance {
			return driver.Instance{ID: id, Kind: "fake", Health: driver.Ready,
				Driver: delayedCatalog{drivertest.New(drivertest.Config{Namespace: id}), delay}}
		}
		// Directory probe times out at 2s; selected-instance probe gets 5s.
		r, err := driver.NewRegistry(instance("slow", 3*time.Second))
		require.NoError(t, err)
		s := &Server{backends: r}
		start := time.Now()
		dir, err, _ := s.catalogForTracked(t.Context(), "", "", nil, "", false, nil)
		require.NoError(t, err)
		require.That(t, time.Since(start) == 2*time.Second && len(dir.rows) == 0, time.Since(start), dir.rows)
		time.Sleep(time.Second) // drain late reply
		synctest.Wait()

		start = time.Now()
		dir, err, _ = s.catalogForTracked(t.Context(), "", "", nil, "slow", false, nil)
		require.NoError(t, err)
		require.That(t, time.Since(start) == 3*time.Second && len(dir.rows) == 1, time.Since(start), dir.rows)

		r2, err := driver.NewRegistry(instance("hung", 6*time.Second))
		require.NoError(t, err)
		s2 := &Server{backends: r2}
		start = time.Now()
		_, err, _ = s2.catalogForTracked(t.Context(), "", "", nil, "hung", false, nil)
		require.That(t, err != nil && time.Since(start) == 5*time.Second, err, time.Since(start))
		time.Sleep(time.Second) // drain late reply
		synctest.Wait()
	})
}

func TestMultiBackendRouteCatalogInstances(t *testing.T) {
	t.Parallel()
	require.That(t, !driverMatchesKey(driver.Instance{Kind: "fake", Driver: drivertest.New(drivertest.Config{Namespace: "a"})}, driver.NativeKey{Kind: "fake", Namespace: "b"}), "mismatched namespace accepted")
	require.That(t, !driverMatchesKey(driver.Instance{Kind: "fake", Driver: usageTestDriver{}}, driver.NativeKey{Kind: "fake"}), "empty namespace matched")
	root := t.TempDir()
	entries := []BackendConfig{}
	for _, id := range []string{"a", "b"} {
		dir := filepath.Join(root, id)
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "models-store.json"), []byte(`{"p":{"models":[{"id":"id/same","name":"shared","thinkingLevelMap":{"high":"high"},"input":["text","image"]}]}}`), 0600))
		entries = append(entries, BackendConfig{ID: id, Name: "Pi", Driver: "pi", Root: dir, Bin: filepath.Join(root, "absent"), Enabled: true})
	}
	var ids []string
	for range 2 {
		cfg := Config{BackendConfigs: entries}
		r, err := configureBackends(&cfg)
		require.NoError(t, err)
		require.That(t, cfg.fileRoot == entries[0].Root, cfg.fileRoot)
		dir, err := (&Server{backends: r}).catalogFor(t.Context(), root, "", nil, "")
		rows := dir.rows
		require.That(t, err == nil && len(rows) == 2 && rows[0].BackendID == "a" && rows[1].BackendID == "b", rows, err)
		require.That(t, rows[0].BackendName != rows[1].BackendName && rows[0].RouteID != rows[1].RouteID && rows[0].Provider == "p" && !rows[0].Available && rows[0].Reason != "" && rows[0].Images && slices.Contains(rows[0].Thinking, "high") && !strings.Contains(rows[0].RouteID, root), rows)
		pair := []string{rows[0].RouteID, rows[1].RouteID}
		require.That(t, ids == nil || slices.Equal(pair, ids), "unstable ids")
		ids = pair
	}
	_, err := os.Stat(filepath.Join(entries[0].Root, "sessions"))
	require.That(t, os.IsNotExist(err), "preview created a store", err)
	a := drivertest.New(drivertest.Config{Models: []driver.Model{{ID: "same"}, {ID: "same"}}})
	r, _ := driver.NewRegistry(driver.Instance{ID: "dup", Kind: "fake", Driver: a, Health: driver.Ready})
	_, err = (&Server{backends: r}).catalogFor(t.Context(), root, "", nil, "")
	require.That(t, err != nil, "duplicate route accepted")
}

func TestResolveEvictedRoute(t *testing.T) {
	t.Parallel()
	var h handle
	h.routes.sending = &routeInput{route: proto.ModelRoute{RouteID: "r", Model: "registered"}}
	h.routes.sending.op.Thinking = "high"
	got, err := h.resolveRoute(t.Context(), "r", "high")
	require.That(t, err == nil && got.Model == "registered", got, err)
	_, err = h.resolveRoute(t.Context(), "r", "low")
	require.That(t, err != nil, "reused registered route with different thinking")
	h.routes.catalog = []proto.ModelRoute{{RouteID: "r", Available: false}}
	_, err = h.resolveRoute(t.Context(), "r", "high")
	require.That(t, err != nil, "bypassed live unavailability")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = h.resolveRoute(ctx, "r", "high")
	require.That(t, err == context.Canceled, err)
}

func TestPiPreviewWithStaleCatalog(t *testing.T) {
	t.Parallel()
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "pi", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}}
	registry, err := configureBackends(&cfg)
	require.NoError(t, err)
	s := Server{cfg: cfg, backends: registry}
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0600))
	}
	write("settings.json", `{"defaultProvider":"p","defaultModel":"new","enabledModels":["new","old","unknown"]}`)
	write("models-store.json", `{"p":{"models":[{"id":"old"}]}}`)
	check := func(name string, images bool) string {
		t.Helper()
		dir, err := s.catalogFor(t.Context(), project, "", nil, "")
		require.NoError(t, err)
		require.Thatf(t, len(dir.rows) == 2 && dir.rows[0].Model == "new" && dir.rows[0].Provider == "p" && dir.rows[0].Name == name && dir.rows[0].Images == images && dir.rows[1].Model == "old" && dir.rows[0].RouteID != "", "unexpected Pi preview: %+v", dir)
		return dir.rows[0].RouteID
	}
	id := check("", true)
	write("models-store.json", `{"p":{"models":[{"id":"old"},{"id":"new","name":"New","input":["image"]}]}}`)
	require.That(t, check("New", true) == id, "catalog update changed the route identity")
}

func TestPreviewRespectsProjectModelScopeOnSecondInstance(t *testing.T) {
	t.Parallel()
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "first", Driver: "pi", Root: t.TempDir(), Enabled: true, Bin: bin},
		{ID: "second", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}}
	registry, err := configureBackends(&cfg)
	require.NoError(t, err)
	s := Server{cfg: cfg, backends: registry}
	require.NoError(t, os.Mkdir(filepath.Join(project, ".pi"), 0700))
	for name, body := range map[string]string{
		filepath.Join(root, "models-store.json"):       `{"p":{"models":[{"id":"a"},{"id":"z"}]}}`,
		filepath.Join(root, "settings.json"):           `{"defaultProvider":"p","defaultModel":"a"}`,
		filepath.Join(project, ".pi", "settings.json"): `{"defaultModel":"z"}`,
	} {
		require.NoError(t, os.WriteFile(name, []byte(body), 0600))
	}
	for _, disabled := range []bool{false, true} {
		if disabled {
			require.NoError(t, os.WriteFile(filepath.Join(project, ".pi", "settings.json"), []byte(`{"defaultModel":"z","enabledModels":["p/a"]}`), 0600))
		}
		dir, err := s.catalogFor(t.Context(), project, "", nil, "")
		require.NoError(t, err)
		var models []string
		for _, r := range dir.rows {
			if r.BackendID == "second" {
				require.That(t, r.Available && r.RouteID != "", r)
				models = append(models, r.Model)
			}
		}
		require.Thatf(t, slices.Contains(models, "a") && slices.Contains(models, "z") != disabled, "disabled=%v rows=%+v", disabled, dir.rows)
	}
}

func TestMultiBackendConfiguration(t *testing.T) {
	root := t.TempDir()
	p := BackendConfig{ID: "one", Driver: "pi", Root: root, Enabled: true}
	alias := filepath.Join(t.TempDir(), "alias")
	require.NoError(t, os.Symlink(root, alias))
	b := p
	b.ID = "two"
	b.Root = alias
	for _, cfg := range []Config{{BackendConfigs: []BackendConfig{p, p}}, {BackendConfigs: []BackendConfig{p, b}}, {BackendConfigs: []BackendConfig{{ID: "x", Driver: "weird"}}}, {BackendConfigs: []BackendConfig{}, BackendOverrides: map[string]BackendOverride{"pi": {}}}, {HandoffBytes: -1}, {HandoffBytes: 17 << 20}, {BackendConfigs: []BackendConfig{{ID: "x", Driver: "pi", Bin: "./local"}}}} {
		_, err := configureBackends(&cfg)
		require.That(t, err != nil, "accepted invalid config")
	}
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(root, "bad"))
	require.NoError(t, os.Symlink(filepath.Join(root, "bad"), filepath.Join(root, "bad")))
	cfg := Config{BackendConfigs: []BackendConfig{{ID: "off", Driver: "pi", Enabled: false}, {ID: "cx", Driver: "codex", Enabled: true, Root: filepath.Join(root, "cx")}}}
	r, err := configureBackends(&cfg)
	require.That(t, err == nil && cfg.fileRoot == "" && len(r.Instances()) == 1 && r.Instances()[0].ID == "cx", cfg, err)
	_, err = r.Writer("cx")
	require.That(t, err != nil, "missing Codex store must not authorize a writer")
	_, err = os.Stat(filepath.Join(root, "cx"))
	require.That(t, os.IsNotExist(err), "touched codex store", err)
}
