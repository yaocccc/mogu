package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	piquota "github.com/yaocccc/mogu/internal/daemon/backend/pi/quota"
	"github.com/yaocccc/mogu/internal/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

var official = Identity{Provider: "openai-codex", BaseURL: "https://chatgpt.com/backend-api/codex"}

const goodPayload = `{"rate_limit":{"primary_window":{"limit_window_seconds":18000,"used_percent":99,"reset_at":1800000000},"secondary_window":{"limit_window_seconds":604800,"used_percent":19.8,"reset_at":1800000000}},"credits":{"has_credits":true,"unlimited":false,"balance":"82334"}}`

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}
}
func put(t *testing.T, root, name string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, name), data, 0600))
}
func fixture(t *testing.T) *Client {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := New(t.TempDir(), filepath.Join(t.TempDir(), "cache"))
	c.Now = func() time.Time { return time.Unix(1700000000, 0) }
	put(t, c.AgentDir, "auth.json", map[string]any{"openai-codex": map[string]any{"type": "oauth", "access": "FAKE-TEST-ACCESS", "refresh": "FAKE-UNUSED-REFRESH", "expires": 1800000000000, "accountId": "FAKE-ACCOUNT"}})
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected request")
		return nil, errors.New("blocked test network")
	})
	t.Cleanup(c.Close)
	return c
}
func TestFetchWeeklyQuotaAndCredits(t *testing.T) {
	c := fixture(t)
	requests := 0
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.URL.String() != usageURL || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer FAKE-TEST-ACCESS" || r.Header.Get("ChatGPT-Account-Id") != "FAKE-ACCOUNT" {
			t.Error("wrong request target, method or authentication")
		}
		return response(200, goodPayload), nil
	})
	snapshot, err := c.FetchContext(context.Background(), official)
	require.Thatf(t, err == nil && snapshot.LoggedIn && snapshot.RemainingPercent != nil && *snapshot.RemainingPercent == 80.2 && snapshot.Credits != nil && *snapshot.Credits == 82334 && snapshot.ResetAt.Unix() == 1800000000 && snapshot.FetchedAt == c.Now() && requests == 1, "invalid quota snapshot: %+v, %v, calls=%d", snapshot, err, requests)
}

func TestCodexSettingsFiles(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		symlink        bool
		requests       int
		wantErr        error
	}{
		{"regular", `{"usageDisplay":{"show":true}}`, false, 1, nil},
		{"symlink", `{"usageDisplay":{"show":true}}`, true, 1, nil},
		{"symlink-disabled", `{"usageDisplay":{"show":false}}`, true, 0, nil},
		// A dangling link, like a missing optional settings file, has no display override.
		{"dangling", "", true, 1, nil},
		{"malformed", "{", true, 0, errConfig},
		{"oversized", "{}" + strings.Repeat(" ", piquota.MaxBody), true, 0, errConfig},
		{"case-sensitive", `{"usageDisplay":{"Show":false}}`, false, 1, nil},
		{"invalid-show", `{"usageDisplay":{"show":"false"}}`, false, 0, nil},
		{"null-show", `{"usageDisplay":{"show":null}}`, false, 0, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixture(t)
			path := filepath.Join(c.AgentDir, "settings.json")
			if tc.symlink {
				target := filepath.Join(t.TempDir(), "dotfile.json")
				require.NoError(t, os.Symlink(target, path))
				path = target
			}
			if tc.settings != "" {
				require.NoError(t, os.WriteFile(path, []byte(tc.settings), 0600))
			}
			requests := 0
			c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				requests++
				require.That(t, r.URL.String() == usageURL, "unexpected quota endpoint")
				return response(200, goodPayload), nil
			})
			s, err := c.FetchContext(t.Context(), official)
			require.Thatf(t, requests == tc.requests && err == tc.wantErr && s.LoggedIn == (tc.requests == 1),
				"requests=%d loggedIn=%t err=%v", requests, s.LoggedIn, err)
			if s.LoggedIn {
				require.That(t, s.RemainingPercent != nil && *s.RemainingPercent == 80.2, s)
			}
		})
	}
}

func TestCodexConfigLinksDoNotBypassOriginOrCredentialChecks(t *testing.T) {
	c := fixture(t) // No request is allowed.
	target := filepath.Join(t.TempDir(), "models.json")
	require.NoError(t, os.Symlink(target, filepath.Join(c.AgentDir, "models.json")))
	require.NoError(t, os.WriteFile(target, []byte(`{"providers":{"openai-codex":{"baseUrl":"https://example.invalid"}}}`), 0600))
	_, ok, err := c.StartupIdentity("", "")
	require.That(t, !ok && err == nil, ok, err)
	s, err := c.FetchContext(t.Context(), official)
	require.That(t, !s.LoggedIn && err == nil, s, err)
}

func TestCodexRejectsLinkedCredentials(t *testing.T) {
	c := fixture(t)
	path := filepath.Join(c.AgentDir, "auth.json")
	require.NoError(t, os.Rename(path, path+".real"))
	require.NoError(t, os.Symlink(path+".real", path))
	s, err := c.FetchContext(t.Context(), official)
	require.That(t, !s.LoggedIn && err == piquota.ErrCredentials, s, err)
}

func TestEligibilityNeverContactsOtherOriginsOrAPIKeys(t *testing.T) {
	for _, id := range []Identity{{"other", official.BaseURL}, {"openai-codex", ""}, {"openai-codex", "http://chatgpt.com"}, {"openai-codex", "https://chatgpt.com.evil.invalid"}, {"openai-codex", "https://chatgpt.com:8443"}, {"openai-codex", "https://user@chatgpt.com"}, {"openai-codex", "not a url"}} {
		c := fixture(t)
		s, err := c.FetchContext(context.Background(), id)
		require.Thatf(t, err == nil && !s.LoggedIn, "ineligible identity passed: %+v %v", s, err)
	}
	for _, record := range []any{nil, map[string]any{"type": "api_key", "key": "FAKE-KEY"}, map[string]any{"type": "oauth", "access": ""}} {
		c := fixture(t)
		put(t, c.AgentDir, "auth.json", map[string]any{"openai-codex": record})
		s, err := c.FetchContext(context.Background(), official)
		require.Thatf(t, err == nil && !s.LoggedIn, "non-OAuth record passed: %+v %v", s, err)
	}
	c := fixture(t)
	put(t, c.AgentDir, "models.json", map[string]any{"providers": map[string]any{"openai-codex": map[string]any{"baseUrl": "https://custom.invalid"}}})
	s, err := c.FetchContext(context.Background(), official)
	require.That(t, err == nil && !s.LoggedIn, "provider override was not blocked")
	c = fixture(t)
	put(t, c.AgentDir, "settings.json", map[string]any{"usageDisplay": map[string]any{"show": false}})
	s, err = c.FetchContext(context.Background(), official)
	require.That(t, err == nil && !s.LoggedIn, "explicit display opt-out was ignored")
	c = fixture(t)
	require.NoError(t, os.Remove(filepath.Join(c.AgentDir, "auth.json")))
	s, err = c.FetchContext(context.Background(), official)
	require.That(t, err == nil && !s.LoggedIn, "missing OAuth record was accepted")
}
func TestExpiredAndInvalidCredentialsAreSanitized(t *testing.T) {
	for _, record := range []map[string]any{{"type": "oauth", "access": "FAKE-SECRET", "expires": 1}, {"type": "oauth", "access": "FAKE-SECRET\r\nHost: other.invalid"}, {"type": "oauth", "access": "FAKE-SECRET", "accountId": "bad\naccount"}} {
		c := fixture(t)
		put(t, c.AgentDir, "auth.json", map[string]any{"openai-codex": record})
		s, err := c.FetchContext(context.Background(), official)
		require.That(t, err != nil && s.LoggedIn && !strings.Contains(err.Error(), "FAKE") && !strings.Contains(err.Error(), c.AgentDir), "invalid credential handling is not safe")
	}
	c := fixture(t)
	require.NoError(t, os.WriteFile(filepath.Join(c.AgentDir, "auth.json"), []byte("FAKE-SECRET malformed"), 0600))
	_, err := c.FetchContext(context.Background(), official)
	require.That(t, err != nil && !strings.Contains(err.Error(), "FAKE") && !strings.Contains(err.Error(), c.AgentDir), "credential parse error leaked details")
}
func TestResponseErrorsDoNotRetainPreviousAccountData(t *testing.T) {
	c := fixture(t)
	status, body := 200, goodPayload
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(status, body), nil })
	s, err := c.FetchContext(context.Background(), official)
	require.That(t, err == nil && s.Credits != nil, "setup quota failed")
	for _, tc := range []struct {
		status int
		body   string
	}{{401, "FAKE-SECRET-RESPONSE"}, {403, "FAKE-SECRET-RESPONSE"}, {503, "FAKE-SECRET-RESPONSE"}, {200, "invalid FAKE-SECRET-RESPONSE"}, {200, "null"}, {200, "[]"}} {
		status, body = tc.status, tc.body
		s, err := c.FetchContext(context.Background(), official)
		require.Thatf(t, err != nil && s.LoggedIn && s.Credits == nil && s.RemainingPercent == nil && s.FetchedAt.IsZero(), "stale or invalid quota: %+v %v", s, err)
		require.That(t, !strings.Contains(err.Error(), "FAKE") && !strings.Contains(err.Error(), c.AgentDir), "response error leaked private details")
	}
}
func TestRedirectsAreNotFollowedAndTransportHasNoProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://unused.invalid:1234")
	plain := New(t.TempDir(), "")
	defer plain.Close()
	transport := plain.HTTP.Transport.(*http.Transport)
	require.That(t, transport.Proxy == nil && !(transport.TLSClientConfig != nil && transport.TLSClientConfig.InsecureSkipVerify), "unsafe production HTTP transport")
	c := fixture(t)
	count := 0
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		count++
		out := response(302, "")
		out.Header.Set("Location", "https://other.invalid/collect")
		return out, nil
	})
	s, err := c.FetchContext(context.Background(), official)
	require.Thatf(t, err != nil && s.LoggedIn && count == 1, "redirect followed or silently accepted: %d %v", count, err)
}

type countedBody struct {
	r      io.Reader
	read   int
	closed bool
}

func (b *countedBody) Read(p []byte) (int, error) { n, err := b.r.Read(p); b.read += n; return n, err }
func (b *countedBody) Close() error               { b.closed = true; return nil }
func TestResponseIsBoundedAndClosed(t *testing.T) {
	c := fixture(t)
	body := &countedBody{r: strings.NewReader(strings.Repeat("x", 2*piquota.MaxBody))}
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { r := response(200, ""); r.Body = body; return r, nil })
	_, err := c.FetchContext(context.Background(), official)
	require.Thatf(t, errors.Is(err, piquota.ErrTooLarge) && body.read == piquota.MaxBody+1 && body.closed, "response limit/cleanup failed: read=%d closed=%v err=%v", body.read, body.closed, err)
}
func TestCancelTimeoutCloseAndNoLateSpawn(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		c := fixture(t)
		c.Timeout = 20 * time.Millisecond
		c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
		_, err := c.FetchContext(context.Background(), official)
		require.That(t, errors.Is(err, context.DeadlineExceeded), err)
	})
	t.Run("close waits", func(t *testing.T) {
		c := fixture(t)
		entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var count atomic.Int32
		c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			count.Add(1)
			close(entered)
			<-r.Context().Done()
			close(cancelled)
			<-release
			return nil, r.Context().Err()
		})
		fetched := make(chan struct{})
		go func() { defer close(fetched); _, _ = c.FetchContext(context.Background(), official) }()
		<-entered
		closed := make(chan struct{})
		go func() { c.Close(); close(closed) }()
		<-cancelled
		select {
		case <-closed:
			t.Fatal("Close returned before Fetch cleanup")
		default:
		}
		close(release)
		select {
		case <-closed:
		case <-time.After(time.Second):
			t.Fatal("Close did not finish")
		}
		<-fetched
		_, err := c.FetchContext(context.Background(), official)
		require.That(t, errors.Is(err, errClosed) && count.Load() == 1, "late request started after Close")
		c.Close()
	})
}
func TestConcurrentFetchCancelsOlderAndCloses(t *testing.T) {
	c := fixture(t)
	var count atomic.Int32
	firstEntered := make(chan struct{})
	c.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if count.Add(1) == 1 {
			close(firstEntered)
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return response(200, goodPayload), nil
	})
	first := make(chan error, 1)
	go func() { _, err := c.FetchContext(context.Background(), official); first <- err }()
	<-firstEntered
	_, err := c.FetchContext(context.Background(), official)
	require.NoError(t, err)
	err = <-first
	require.Thatf(t, errors.Is(err, context.Canceled), "previous identity request survived: %v", err)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Go(func() {
			_, err := c.FetchContext(context.Background(), official)
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, errClosed) {
				t.Error(err)
			}
		})
	}
	c.Close()
	wg.Wait()
}
