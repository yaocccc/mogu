package codex

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/require"
)

func goodQuotaCache(t *testing.T, c *Client) string {
	t.Helper()
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(200, goodPayload), nil })
	_, err := c.FetchContext(context.Background(), official)
	require.NoError(t, err)
	record, _, err := c.credentials(c.now())
	require.NoError(t, err)
	return c.quotaCachePath(record)
}

func TestQuotaCacheStartupAndIsolation(t *testing.T) {
	c := fixture(t)
	path := goodQuotaCache(t, c)
	got, want := filepath.Dir(path), filepath.Join(c.cacheDir, "quota-v1")
	require.Thatf(t, got == want, "cache directory: %q, want %q", got, want)
	data, err := os.ReadFile(path)
	require.Thatf(t, err == nil && !strings.Contains(string(data)+filepath.Base(path), "FAKE-"), "cache missing or contains credential material: %v", err)
	for _, p := range []string{path, filepath.Dir(path)} {
		info, err := os.Stat(p)
		require.Thatf(t, err == nil && quota.PrivateMode(info.Mode()), "cache is not private: %v", err)
	}
	_, err = os.Lstat(filepath.Join(os.Getenv("HOME"), ".pi"))
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "cache written under HOME: %v", err)
	// pi-goui's cache of the same login is not read: another cache root sees
	// nothing, and a client without a cache root has no disk cache.
	legacy := filepath.Join(os.Getenv("HOME"), ".pi", "cache", "pi-goui", "quota-v1")
	require.NoError(t, os.MkdirAll(legacy, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(legacy, filepath.Base(path)), data, 0600))
	for _, root := range []string{filepath.Join(t.TempDir(), "cache"), ""} {
		fresh := New(c.agentDir, root)
		fresh.now = c.now
		require.Thatf(t, !cached(fresh, official), "cache root %q read another cache", root)
		fresh.Close()
	}
	warm := New(c.agentDir, c.cacheDir)
	defer warm.Close()
	warm.now = c.now
	warm.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("attempted HTTP during local cache load")
		return nil, errRequest
	})
	s, ok := warm.LoadCached(official)
	require.Thatf(t, ok && s.RemainingPercent != nil && *s.RemainingPercent == 80.2 && s.Credits != nil && *s.Credits == 82334 && s.FetchedAt.Equal(warm.now()), "cached quota missing: %+v", s)
	require.That(t, !cached(warm, Identity{Provider: "openai-codex", BaseURL: "https://chatgpt.com.invalid"}), "unofficial origin reused cache")
	other := New(t.TempDir(), c.cacheDir)
	defer other.Close()
	other.now = warm.now
	setQuotaLogin(t, other, "FAKE-TEST-ACCESS", "FAKE-ACCOUNT", 1800000000000)
	require.That(t, !cached(other, official), "data shared across agent roots")
	setQuotaLogin(t, warm, "FAKE-ROTATED-ACCESS", "FAKE-ACCOUNT", 1800000000000)
	require.That(t, cached(warm, official), "same account did not survive token refresh")
	setQuotaLogin(t, warm, "FAKE-ROTATED-ACCESS", "FAKE-OTHER-ACCOUNT", 1800000000000)
	require.That(t, !cached(warm, official), "data shared across accounts")
	require.NoError(t, os.Remove(filepath.Join(warm.agentDir, "auth.json")))
	require.That(t, !cached(warm, official), "quota remained available after logout")
}

func setQuotaLogin(t *testing.T, c *Client, token, account string, expiration int64) {
	t.Helper()
	put(t, c.agentDir, "auth.json", map[string]any{"openai-codex": map[string]any{
		"type": "oauth", "access": token, "accountId": account, "expires": expiration,
	}})
}

func TestQuotaCacheTokenFallbackAndInvalidation(t *testing.T) {
	c := fixture(t)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-A", "", 1800000000000)
	path := goodQuotaCache(t, c)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1800000000000)
	require.That(t, !cached(c, official), "token with no account ID reused another token's quota")
	otherPath := goodQuotaCache(t, c)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-A", "", 1800000000000)
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(503, ""), nil })
	_, err := c.FetchContext(context.Background(), official)
	require.Thatf(t, errors.Is(err, errRequest), "unexpected temporary error: %v", err)
	require.That(t, cached(c, official), "temporary error discarded the successful snapshot")
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(401, ""), nil })
	_, err = c.FetchContext(context.Background(), official)
	require.Thatf(t, errors.Is(err, errUnauthorized), "expected authorization error: %v", err)
	_, err = os.Stat(path)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "invalid account cache not removed: %v", err)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1800000000000)
	require.That(t, cached(c, official), "invalidated another login's cache")
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1)
	require.That(t, !cached(c, official), "expired credential reused cached quota")
	_, err = c.FetchContext(context.Background(), official)
	require.Thatf(t, errors.Is(err, errExpired), "expected expired login error: %v", err)
	_, err = os.Stat(otherPath)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "expired login cache not removed: %v", err)
}

func TestQuotaCacheRejectsBadOrDisabledData(t *testing.T) {
	c := fixture(t)
	path := goodQuotaCache(t, c)
	now := c.now()
	pct := 60.0
	valid := Snapshot{LoggedIn: true, RemainingPercent: &pct, FetchedAt: now, ResetAt: now.Add(time.Hour)}
	for name, change := range map[string]func(*Snapshot){
		"stale":              func(s *Snapshot) { s.FetchedAt = now.Add(-quotaCacheTTL) },
		"future":             func(s *Snapshot) { s.FetchedAt = now.Add(time.Second) },
		"reset":              func(s *Snapshot) { s.ResetAt = now },
		"empty":              func(s *Snapshot) { s.RemainingPercent = nil; s.ResetAt = time.Time{} },
		"invalid percentage": func(s *Snapshot) { bad := 101.0; s.RemainingPercent = &bad },
	} {
		t.Run(name, func(t *testing.T) {
			s := valid
			change(&s)
			put(t, filepath.Dir(path), filepath.Base(path), s)
			require.That(t, !cached(c, official), "invalid snapshot accepted")
		})
	}
	require.NoError(t, os.WriteFile(path, []byte("broken json"), 0600))
	require.That(t, !cached(c, official), "corrupt cache accepted")
	// A valid but empty wire response must not persist its zero-value data.
	c.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return response(200, `{}`), nil })
	_, err := c.FetchContext(context.Background(), official)
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "empty snapshot written: %v", err)
	put(t, filepath.Dir(path), filepath.Base(path), valid)
	put(t, c.agentDir, "settings.json", map[string]any{"usageDisplay": map[string]any{"show": false}})
	require.That(t, !cached(c, official), "display opt-out ignored")
	put(t, c.agentDir, "settings.json", map[string]any{})
	put(t, c.agentDir, "models.json", map[string]any{"providers": map[string]any{"openai-codex": map[string]any{"baseUrl": "https://custom.invalid"}}})
	require.That(t, !cached(c, official), "custom provider override ignored")
}

func cached(c *Client, id Identity) bool {
	_, ok := c.LoadCached(id)
	return ok
}
