package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/proto"
)

func TestReviewDefaultPreviewRoute(t *testing.T) {
	s := Server{cfg: Config{DefaultBackend: "second"}}
	models := []driver.RouteModel{{}, {Default: true}}
	rows := []proto.ModelRoute{{RouteID: "a"}, {RouteID: "b"}}
	i := driver.Instance{ID: "second", Health: driver.Ready}
	dir := routeDirectory{rows: rows, defaultRoute: s.draftDefault(i, models, rows)}
	var out proto.ModelsPreviewResult
	dir.applyPreview(&out, "")
	if out.DefaultRoute != "b" {
		t.Fatal(out)
	}
	dir.applyPreview(&out, "history")
	if out.DefaultRoute != "" {
		t.Fatal(out)
	}
	i.Health = driver.Unavailable
	if s.draftDefault(i, models, rows) != "" {
		t.Fatal("unavailable default")
	}
	i.Health, i.ID = driver.Ready, "first"
	if s.draftDefault(i, models, rows) != "" {
		t.Fatal("substituted another backend")
	}
}

func TestPiPreviewWithStaleCatalog(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "pi", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}, DefaultBackend: "pi"}
	registry, err := configureBackends(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := Server{cfg: cfg, backends: registry}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(root, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("settings.json", `{"defaultProvider":"p","defaultModel":"new","enabledModels":["new","old","unknown"]}`)
	write("models-store.json", `{"p":{"models":[{"id":"old"}]}}`)
	check := func(name string, images bool) string {
		t.Helper()
		dir, err := s.catalogFor(t.Context(), project, "", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if len(dir.rows) != 2 || dir.rows[0].Model != "new" || dir.rows[0].Provider != "p" ||
			dir.rows[0].Name != name || dir.rows[0].Images != images || dir.rows[1].Model != "old" ||
			dir.defaultRoute == "" || dir.defaultRoute != dir.rows[0].RouteID {
			t.Fatalf("unexpected Pi preview: %+v", dir)
		}
		return dir.defaultRoute
	}
	id := check("", true)
	write("models-store.json", `{"p":{"models":[{"id":"old"},{"id":"new","name":"New","input":["image"]}]}}`)
	if check("New", true) != id {
		t.Fatal("catalog update changed the default route identity")
	}
}

func TestPreviewUsesProjectModelOnDefaultPiInstance(t *testing.T) {
	root, project := t.TempDir(), t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{BackendConfigs: []BackendConfig{
		{ID: "first", Driver: "pi", Root: t.TempDir(), Enabled: true, Bin: bin},
		{ID: "second", Driver: "pi", Root: root, Enabled: true, Bin: bin},
	}, DefaultBackend: "second"}
	registry, err := configureBackends(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	s := Server{cfg: cfg, backends: registry}
	if err := os.Mkdir(filepath.Join(project, ".pi"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		filepath.Join(root, "models-store.json"):       `{"p":{"models":[{"id":"a"},{"id":"z"}]}}`,
		filepath.Join(root, "settings.json"):           `{"defaultProvider":"p","defaultModel":"a"}`,
		filepath.Join(project, ".pi", "settings.json"): `{"defaultModel":"z"}`,
	} {
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, disabled := range []bool{false, true} {
		if disabled {
			if err := os.WriteFile(filepath.Join(project, ".pi", "settings.json"), []byte(`{"defaultModel":"z","enabledModels":["p/a"]}`), 0600); err != nil {
				t.Fatal(err)
			}
		}
		dir, err := s.catalogFor(t.Context(), project, "", nil, "")
		if err != nil {
			t.Fatal(err)
		}
		var pv proto.ModelsPreviewResult
		dir.applyPreview(&pv, "")
		var want string
		for _, r := range pv.Routes {
			if r.BackendID == "second" && r.Model == "z" {
				want = r.RouteID
			}
		}
		if (want == "") != disabled || pv.DefaultRoute != want {
			t.Fatalf("disabled=%v preview=%+v", disabled, pv)
		}
	}
}
