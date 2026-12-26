package quota

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	shared "github.com/yaocccc/mogu/internal/daemon/quota"
	"github.com/yaocccc/mogu/internal/require"
)

func goodQuotaCache(t *testing.T, c *CodexClient) string {
	t.Helper()
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(200, goodCodexPayload), nil })
	_, err := c.FetchContext(context.Background(), officialCodex)
	require.NoError(t, err)
	record, _, err := c.credentials(c.Now())
	require.NoError(t, err)
	return c.quotaCachePath(record)
}

func TestQuotaCacheStartupAndIsolation(t *testing.T) {
	c := codexFixture(t)
	path := goodQuotaCache(t, c)
	got, want := filepath.Dir(path), filepath.Join(c.CacheDir, "quota-v1")
	require.Thatf(t, got == want, "cache directory: %q, want %q", got, want)
	data, err := os.ReadFile(path)
	require.Thatf(t, err == nil && !strings.Contains(string(data)+filepath.Base(path), "FAKE-"), "cache missing or contains credential material: %v", err)
	for _, p := range []string{path, filepath.Dir(path)} {
		info, err := os.Stat(p)
		require.Thatf(t, err == nil && shared.PrivateMode(info.Mode()), "cache is not private: %v", err)
	}
	_, err = os.Lstat(filepath.Join(os.Getenv("HOME"), ".pi"))
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "cache written under HOME: %v", err)
	// Never borrow another client's cache, even for the same login.
	otherCache := filepath.Join(os.Getenv("HOME"), ".pi", "cache", "other-client", "quota-v1")
	require.NoError(t, os.MkdirAll(otherCache, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(otherCache, filepath.Base(path)), data, 0600))
	for _, root := range []string{filepath.Join(t.TempDir(), "cache"), ""} {
		fresh := NewCodex(c.AgentDir, root)
		fresh.Now = c.Now
		require.Thatf(t, !codexCached(fresh, officialCodex), "cache root %q read another cache", root)
		fresh.Close()
	}
	warm := NewCodex(c.AgentDir, c.CacheDir)
	defer warm.Close()
	warm.Now = c.Now
	warm.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("attempted HTTP during local cache load")
		return nil, ErrRequest
	})
	s, ok := warm.LoadCached(officialCodex)
	require.Thatf(t, ok && s.RemainingPercent != nil && *s.RemainingPercent == 80.2 && s.Credits != nil && *s.Credits == 82334 && s.FetchedAt.Equal(warm.Now()), "cached quota missing: %+v", s)
	require.That(t, !codexCached(warm, CodexIdentity{Provider: "openai-codex", BaseURL: "https://chatgpt.com.invalid"}), "unofficial origin reused cache")
	other := NewCodex(t.TempDir(), c.CacheDir)
	defer other.Close()
	other.Now = warm.Now
	setQuotaLogin(t, other, "FAKE-TEST-ACCESS", "FAKE-ACCOUNT", 1800000000000)
	require.That(t, !codexCached(other, officialCodex), "data shared across agent roots")
	setQuotaLogin(t, warm, "FAKE-ROTATED-ACCESS", "FAKE-ACCOUNT", 1800000000000)
	require.That(t, codexCached(warm, officialCodex), "same account did not survive token refresh")
	setQuotaLogin(t, warm, "FAKE-ROTATED-ACCESS", "FAKE-OTHER-ACCOUNT", 1800000000000)
	require.That(t, !codexCached(warm, officialCodex), "data shared across accounts")
	require.NoError(t, os.Remove(filepath.Join(warm.AgentDir, "auth.json")))
	require.That(t, !codexCached(warm, officialCodex), "quota remained available after logout")
}

func setQuotaLogin(t *testing.T, c *CodexClient, token, account string, expiration int64) {
	t.Helper()
	putJSON(t, c.AgentDir, "auth.json", map[string]any{"openai-codex": map[string]any{
		"type": "oauth", "access": token, "accountId": account, "expires": expiration,
	}})
}

func TestQuotaCacheTokenFallbackAndInvalidation(t *testing.T) {
	c := codexFixture(t)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-A", "", 1800000000000)
	path := goodQuotaCache(t, c)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1800000000000)
	require.That(t, !codexCached(c, officialCodex), "token with no account ID reused another token's quota")
	otherPath := goodQuotaCache(t, c)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-A", "", 1800000000000)
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(503, ""), nil })
	_, err := c.FetchContext(context.Background(), officialCodex)
	require.Thatf(t, errors.Is(err, ErrRequest), "unexpected temporary error: %v", err)
	require.That(t, codexCached(c, officialCodex), "temporary error discarded the successful snapshot")
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(401, ""), nil })
	_, err = c.FetchContext(context.Background(), officialCodex)
	require.Thatf(t, errors.Is(err, ErrUnauthorized), "expected authorization error: %v", err)
	_, err = os.Stat(path)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "invalid account cache not removed: %v", err)
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1800000000000)
	require.That(t, codexCached(c, officialCodex), "invalidated another login's cache")
	setQuotaLogin(t, c, "FAKE-NO-ACCOUNT-B", "", 1)
	require.That(t, !codexCached(c, officialCodex), "expired credential reused cached quota")
	_, err = c.FetchContext(context.Background(), officialCodex)
	require.Thatf(t, errors.Is(err, ErrExpired), "expected expired login error: %v", err)
	_, err = os.Stat(otherPath)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "expired login cache not removed: %v", err)
}

func TestQuotaCacheRejectsBadOrDisabledData(t *testing.T) {
	c := codexFixture(t)
	path := goodQuotaCache(t, c)
	now := c.Now()
	pct := 60.0
	valid := CodexSnapshot{LoggedIn: true, RemainingPercent: &pct, FetchedAt: now, ResetAt: now.Add(time.Hour)}
	for name, change := range map[string]func(*CodexSnapshot){
		"stale":              func(s *CodexSnapshot) { s.FetchedAt = now.Add(-codexCacheTTL) },
		"future":             func(s *CodexSnapshot) { s.FetchedAt = now.Add(time.Second) },
		"reset":              func(s *CodexSnapshot) { s.ResetAt = now },
		"empty":              func(s *CodexSnapshot) { s.RemainingPercent = nil; s.ResetAt = time.Time{} },
		"invalid percentage": func(s *CodexSnapshot) { bad := 101.0; s.RemainingPercent = &bad },
	} {
		t.Run(name, func(t *testing.T) {
			s := valid
			change(&s)
			putJSON(t, filepath.Dir(path), filepath.Base(path), s)
			require.That(t, !codexCached(c, officialCodex), "invalid snapshot accepted")
		})
	}
	require.NoError(t, os.WriteFile(path, []byte("broken json"), 0600))
	require.That(t, !codexCached(c, officialCodex), "corrupt cache accepted")
	// A valid but empty wire response must not persist its zero-value data.
	c.HTTP.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) { return httpResponse(200, `{}`), nil })
	_, err := c.FetchContext(context.Background(), officialCodex)
	require.NoError(t, err)
	_, err = os.Stat(path)
	require.Thatf(t, errors.Is(err, os.ErrNotExist), "empty snapshot written: %v", err)
	putJSON(t, filepath.Dir(path), filepath.Base(path), valid)
	putJSON(t, c.AgentDir, "settings.json", map[string]any{"usageDisplay": map[string]any{"show": false}})
	require.That(t, !codexCached(c, officialCodex), "display opt-out ignored")
	putJSON(t, c.AgentDir, "settings.json", map[string]any{})
	putJSON(t, c.AgentDir, "models.json", map[string]any{"providers": map[string]any{"openai-codex": map[string]any{"baseUrl": "https://custom.invalid"}}})
	require.That(t, !codexCached(c, officialCodex), "custom provider override ignored")
}

func codexCached(c *CodexClient, id CodexIdentity) bool {
	_, ok := c.LoadCached(id)
	return ok
}
