package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

const claudeFixture = `{"five_hour":{"utilization":80},"seven_day":{"utilization":5,"utilization_precise":4.9,"resets_at":"%s"},"seven_day_opus":null,"seven_day_sonnet":null,"seven_day_cowork":null,"usage_scopes":null,"limits":[{"kind":"session","percent":19},{"kind":"weekly_all","percent":20},{"kind":"weekly_scoped","percent":10,"percent_precise":9.2,"scope":{"model":{"id":null,"display_name":"Fable"}},"resets_at":"%s"}]}`

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func httpResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}

func claudeClientFixture(t *testing.T) *ClaudeClient {
	t.Helper()
	h := t.TempDir()
	t.Setenv("HOME", h)
	t.Setenv("USERPROFILE", h)
	c := NewClaude(t.TempDir(), filepath.Join(t.TempDir(), "cache"))
	t.Cleanup(c.Close)
	return c
}

func writeClaudeAuth(t *testing.T, c *ClaudeClient, r string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(c.AgentDir, "auth.json"), []byte(`{"anthropic":`+r+`}`), 0600))
}

func TestFixedOriginAndWeeklyLimits(t *testing.T) {
	c := claudeClientFixture(t)
	writeClaudeAuth(t, c, `{"type":"oauth","access":"local-fixture"}`)
	t.Setenv("HTTPS_PROXY", "http://bad.example:1234")
	require.That(t, c.HTTP.Transport.(*http.Transport).Proxy == nil, "proxy enabled")
	reset := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		require.That(t, r.URL.String() == claudeUsageURL && r.URL.Host == "api.anthropic.com" && r.Method == "GET" && r.Header.Get("Authorization") == "Bearer local-fixture" && r.Header.Get("anthropic-beta") == "oauth-2025-04-20" && r.Header.Get("Accept") == "application/json", "incorrect target or headers")
		return httpResponse(200, fmt.Sprintf(claudeFixture, reset, reset)), nil
	})
	s, e := c.FetchContext(context.Background())
	require.That(t, e == nil && s.LoggedIn && *s.Weekly.RemainingPercent == 95.1 && len(s.Models) == 1 && s.Models[0].Name == "Fable" && *s.Models[0].RemainingPercent == 90.8 && s.Models[0].ResetAt.Format(time.RFC3339Nano) == reset, s, e)
	got, ok := c.LoadCached()
	require.That(t, ok && got.FetchedAt.Equal(s.FetchedAt), "missing fresh account cache")
	calls := 0
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		require.That(t, r.URL.String() == claudeUsageURL, "redirect received credential")
		resp := httpResponse(302, "")
		resp.Header.Set("Location", "https://elsewhere.invalid/")
		return resp, nil
	})
	got, e = c.FetchContext(context.Background())
	require.That(t, got.LoggedIn && e != nil && calls == 1, "redirect not rejected")
	writeClaudeAuth(t, c, `{"type":"oauth","access":"different-login"}`)
	got, ok = c.LoadCached()
	require.That(t, !ok && got.LoggedIn && got.Weekly.RemainingPercent == nil, "account cache leak")
}

func TestUsageDisplayOptOutAndMalformed(t *testing.T) {
	c := claudeClientFixture(t)
	writeClaudeAuth(t, c, `{"type":"oauth","access":"local-fixture"}`)
	c.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected quota request")
		return nil, nil
	}))
	path := filepath.Join(c.AgentDir, "settings.json")
	for _, tc := range []struct {
		settings string
		wantErr  error
	}{
		{`{"usageDisplay":{"show":false}}`, nil},
		{`{"usageDisplay":{"show":"false"}}`, errClaudeUnavailable},
	} {
		require.NoError(t, os.WriteFile(path, []byte(tc.settings), 0600))
		s, err := c.FetchContext(t.Context())
		require.That(t, err == tc.wantErr && !s.LoggedIn && s.Weekly.RemainingPercent == nil && len(s.Models) == 0, tc.settings, s, err)
	}
}

func TestUnavailableAndExpiredCredentials(t *testing.T) {
	c := claudeClientFixture(t)
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil })
	for _, tc := range []struct {
		record string
		in     bool
	}{{"", false}, {`{"type":"api_key","key":"test"}`, false}, {`{"type":"oauth"}`, false}, {`{"type":"oauth","access":"a","expires":1}`, true}} {
		if tc.record != "" {
			writeClaudeAuth(t, c, tc.record)
		}
		s, _ := c.FetchContext(context.Background())
		cached, ok := c.LoadCached()
		require.That(t, s.LoggedIn == tc.in && s.Weekly.RemainingPercent == nil && cached.LoggedIn == tc.in && !ok, s)
	}
}

func TestWeeklyFallbackAndInvalidValues(t *testing.T) {
	limits := []map[string]any{{"kind": "weekly_all", "percent": 101, "resets_at": "bad"}, {"kind": "weekly_scoped", "percent": nil, "scope": nil}}
	for i := range 6 {
		limits = append(limits, map[string]any{"kind": "weekly_scoped", "scope": map[string]any{"model": map[string]string{"display_name": fmt.Sprint(i)}}, "percent": nil})
	}
	b, _ := json.Marshal(map[string]any{"seven_day": nil, "limits": limits})
	s, e := decodeClaude(b, time.Now())
	require.That(t, e == nil && *s.Weekly.RemainingPercent == 0 && s.Weekly.ResetAt.IsZero() && len(s.Models) == 4 && s.Models[3].Name == "3" && s.Models[0].RemainingPercent == nil, s, e)
	for _, v := range []string{`null`, `"NaN"`, `1e999`} {
		s, e = decodeClaude([]byte(`{"seven_day":{"utilization":`+v+`}}`), time.Now())
		require.That(t, e == nil && s.Weekly.RemainingPercent == nil, s, e)
	}
}

func TestQuotaTransportDeadlines(t *testing.T) {
	c := claudeClientFixture(t)
	tr := c.HTTP.Transport.(*http.Transport)
	require.That(t, tr.DialContext != nil && tr.TLSHandshakeTimeout > 0 && tr.ResponseHeaderTimeout > 0 && tr.TLSHandshakeTimeout <= c.HTTP.Timeout, "dial, TLS or header phase has no bound")
}

func TestLateFetchCannotChangeCurrentCache(t *testing.T) {
	for _, newer := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusOK} {
		t.Run(http.StatusText(newer), func(t *testing.T) {
			c := claudeClientFixture(t)
			writeClaudeAuth(t, c, `{"type":"oauth","access":"fixture"}`)
			reset := time.Now().UTC().Add(time.Hour).Format(time.RFC3339Nano)
			body := fmt.Sprintf(claudeFixture, reset, reset)
			c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(200, body), nil })
			_, err := c.FetchContext(context.Background())
			require.NoError(t, err)
			entered, release := make(chan struct{}), make(chan struct{})
			var calls atomic.Int32
			c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
				if calls.Add(1) == 1 {
					close(entered)
					<-release // a late response can race cancellation
					if newer == http.StatusOK {
						return httpResponse(http.StatusUnauthorized, ""), nil
					}
					return httpResponse(http.StatusOK, body), nil
				}
				return httpResponse(newer, body), nil
			})
			old := make(chan error, 1)
			go func() { _, err := c.FetchContext(context.Background()); old <- err }()
			<-entered
			current, err := c.FetchContext(context.Background())
			close(release)
			previous := <-old
			got, hit := c.LoadCached()
			want := newer == http.StatusOK
			require.Thatf(t, hit == want && (err == nil) == want && !(want && !got.FetchedAt.Equal(current.FetchedAt)), "late response changed newer cache: status %d, hit %v", newer, hit)
			require.That(t, previous != nil, "superseded request published a result")
		})
	}
}

func TestAuthorizationFailureAndCancellation(t *testing.T) {
	c := claudeClientFixture(t)
	writeClaudeAuth(t, c, `{"type":"oauth","access":"fixture"}`)
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(403, "fixture"), nil })
	s, e := c.FetchContext(context.Background())
	require.That(t, e != nil && s.LoggedIn && s.Weekly.RemainingPercent == nil && !strings.Contains(e.Error(), "fixture"), "request failure must preserve placeholder without leaking secrets")
	started := make(chan struct{})
	done := make(chan error, 1)
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		close(started)
		<-r.Context().Done()
		return nil, context.Canceled
	})
	go func() { _, e := c.FetchContext(context.Background()); done <- e }()
	<-started
	c.Close()
	require.That(t, <-done != nil, "close did not cancel request")
}
