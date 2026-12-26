package driver

import (
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func titleReq(id string, modified int64) TitleRequest {
	return TitleRequest{Key: NativeKey{Kind: "pi", Namespace: "/ns", ID: id}, CWD: "/cwd", Modified: modified}
}

func TestTitleCacheVersions(t *testing.T) {
	t.Parallel()
	var c TitleCache
	req := titleReq("a", 10)
	c.Put(req, 100, 5, Title{Name: "old"})
	got, ok := c.Cached(req)
	require.That(t, ok && got.Name == "old", "indexed version missed", got, ok)
	_, ok = c.Get(req, 100, 6)
	require.That(t, !ok, "size change hit")
	_, ok = c.Get(req, 101, 5)
	require.That(t, !ok, "version change hit")
	other := req
	other.CWD = "/other"
	_, ok = c.Cached(other)
	require.That(t, !ok, "cwd change hit")
	newer := titleReq("a", 20)
	_, ok = c.Cached(newer)
	require.That(t, !ok, "newer activity hit before verification")
	// Re-verifying the same exact version accepts the new catalog activity.
	got, ok = c.Get(newer, 100, 5)
	require.That(t, ok && got.Name == "old", "exact version missed")
	_, ok = c.Cached(newer)
	require.That(t, ok, "verified activity missed")
	// A new version replaces the old one rather than accumulating.
	c.Put(newer, 200, 7, Title{Name: "new"})
	require.That(t, len(c.entries) == 1 && c.order.Len() == 1, "kept stale version", len(c.entries), c.order.Len())
	_, ok = c.Get(newer, 100, 5)
	require.That(t, !ok, "replaced version hit")
	c.Forget(newer.Key)
	_, ok = c.Cached(newer)
	require.That(t, !ok && len(c.entries) == 0 && c.order.Len() == 0, "Forget kept entry")
}

func TestTitleCacheEvictsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	c := TitleCache{limit: 3}
	for i := range 3 {
		c.Put(titleReq(fmt.Sprint(i), 1), 1, 1, Title{Name: fmt.Sprint(i)})
	}
	if _, ok := c.Cached(titleReq("0", 1)); !ok { // 0 becomes most recent
		t.Fatal("missing 0")
	}
	c.Put(titleReq("3", 1), 1, 1, Title{})
	if _, ok := c.Cached(titleReq("1", 1)); ok {
		t.Fatal("did not evict least recent entry")
	}
	for _, id := range []string{"0", "2", "3"} {
		_, ok := c.Cached(titleReq(id, 1))
		require.That(t, ok, "evicted", id)
	}
	require.That(t, len(c.entries) == 3 && c.order.Len() == 3, "size", len(c.entries), c.order.Len())
}
