package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestReviewDefaultPreviewRoute(t *testing.T) {
	s := Server{cfg: Config{DefaultBackend: "second"}}
	models := []driver.RouteModel{{}, {Default: true}}
	rows := []proto.ModelRoute{{RouteID: "a"}, {RouteID: "b"}}
	i := driver.Instance{ID: "second", Health: driver.Ready}
	dir := routeDirectory{rows: rows, defaultRoute: s.draftDefault(i, models, rows)}
	var out proto.ModelsPreviewResult
	dir.applyPreview(&out, "")
	require.That(t, out.DefaultRoute == "b", out)
	dir.applyPreview(&out, "history")
	require.That(t, out.DefaultRoute == "", out)
	i.Health = driver.Unavailable
	require.That(t, s.draftDefault(i, models, rows) == "", "unavailable default")
	i.Health, i.ID = driver.Ready, "first"
	require.That(t, s.draftDefault(i, models, rows) == "", "substituted another backend")
}

func TestPiPreviewWithStaleCatalog(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "pi", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}, DefaultBackend: "pi"}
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
		if len(dir.rows) != 2 || dir.rows[0].Model != "new" || dir.rows[0].Provider != "p" ||
			dir.rows[0].Name != name || dir.rows[0].Images != images || dir.rows[1].Model != "old" ||
			dir.defaultRoute == "" || dir.defaultRoute != dir.rows[0].RouteID {
			t.Fatalf("unexpected Pi preview: %+v", dir)
		}
		return dir.defaultRoute
	}
	id := check("", true)
	write("models-store.json", `{"p":{"models":[{"id":"old"},{"id":"new","name":"New","input":["image"]}]}}`)
	require.That(t, check("New", true) == id, "catalog update changed the default route identity")
}

func TestPreviewUsesProjectModelOnDefaultPiInstance(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	require.NoError(t, err)
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "first", Driver: "pi", Root: t.TempDir(), Enabled: true, Bin: bin},
		{ID: "second", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}, DefaultBackend: "second"}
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
		var pv proto.ModelsPreviewResult
		dir.applyPreview(&pv, "")
		var want string
		for _, r := range pv.Routes {
			if r.BackendID == "second" && r.Model == "z" {
				want = r.RouteID
			}
		}
		require.Thatf(t, (want == "") == disabled && pv.DefaultRoute == want, "disabled=%v preview=%+v", disabled, pv)
	}
}
