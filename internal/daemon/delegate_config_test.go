package daemon

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDelegateConfigValidation(t *testing.T) {
	const valid = `{"backends":[{"id":"worker","enabled":true}],"delegates":{"review":{"backend":"worker","model":"p/m","description":"Review changes"}}}`
	cfg, err := decodeConfig("test", []byte(valid))
	require.NoError(t, err)
	require.That(t, cfg.Delegates["review"].Model == "p/m", cfg.Delegates)
	empty, err := driver.NewRegistry()
	require.NoError(t, err)
	_, err = configureBackends(&Config{Backends: empty, Delegates: cfg.Delegates})
	require.That(t, err != nil && strings.Contains(err.Error(), "delegates.review.backend"), err)
	for _, bad := range []string{
		strings.Replace(valid, `"review"`, `" "`, 1),
		strings.Replace(valid, `"worker"`, `"other"`, 1),
		strings.Replace(valid, `true`, `false`, 1),
		strings.Replace(valid, `"p/m"`, `" "`, 1),
		strings.Replace(valid, `"Review changes"`, `""`, 1),
		strings.Replace(valid, `"description"`, `"extra":true,"description"`, 1),
		strings.Replace(valid, `"model"`, `"Model":"m","model"`, 1),
		strings.Replace(valid, `"p/m"`, `null`, 1),
	} {
		if _, err := decodeConfig("test", []byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestDelegateRoute(t *testing.T) {
	instance := func(id string) driver.Instance {
		return driver.Instance{ID: id, Kind: "fake", Health: driver.Ready, Capabilities: driver.Capabilities{SetThinking: true},
			Driver: drivertest.New(drivertest.Config{Namespace: id, RouteModels: []driver.RouteModel{
				{Model: driver.Model{Provider: "p", ID: "m"}, Thinking: []string{"high"}},
				{Model: driver.Model{Provider: "q", ID: "m"}},
				{Model: driver.Model{Provider: "q", ID: "other"}},
				{Model: driver.Model{Provider: "p", ID: "q/other"}},
				{Model: driver.Model{Provider: "q", ID: "org/model"}},
			}})}
	}
	r, err := driver.NewRegistry(instance("first"), instance("worker"))
	require.NoError(t, err)
	s := Server{backends: r}
	cwd := t.TempDir()
	for _, tc := range []struct{ model, thinking, provider string }{
		{"p/m", "high", "p"}, {"other", "", "q"}, {"m", "", ""}, {"p/m", "low", ""}, {"missing", "", ""},
		{"org/model", "", "q"}, {"p/q/other", "", "p"},
	} {
		row, err := s.delegateRoute(t.Context(), cwd, DelegateProfile{Backend: "worker", Model: tc.model, Thinking: tc.thinking})
		if tc.provider == "" {
			require.That(t, err != nil, tc, row)
		} else {
			require.NoError(t, err)
			require.That(t, row.BackendID == "worker" && row.Provider == tc.provider && row.RouteID != "", tc, row)
		}
	}
	_, err = s.delegateRoute(t.Context(), cwd, DelegateProfile{Backend: "worker", Model: "q/other"})
	require.That(t, routeReason(err, "") == "ambiguous_model", err)
}
