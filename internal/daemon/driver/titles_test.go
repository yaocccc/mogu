package driver

import (
	"fmt"
	"testing"
)

func titleReq(id string, modified int64) TitleRequest {
	return TitleRequest{Key: NativeKey{Kind: "pi", Namespace: "/ns", ID: id}, CWD: "/cwd", Modified: modified}
}

func TestTitleCacheVersions(t *testing.T) {
	var c TitleCache
	req := titleReq("a", 10)
	c.Put(req, 100, 5, Title{Name: "old"})
	if got, ok := c.Cached(req); !ok || got.Name != "old" {
		t.Fatal("indexed version missed", got, ok)
	}
	if _, ok := c.Get(req, 100, 6); ok {
		t.Fatal("size change hit")
	}
	if _, ok := c.Get(req, 101, 5); ok {
		t.Fatal("version change hit")
	}
	other := req
	other.CWD = "/other"
	if _, ok := c.Cached(other); ok {
		t.Fatal("cwd change hit")
	}
	newer := titleReq("a", 20)
	if _, ok := c.Cached(newer); ok {
		t.Fatal("newer activity hit before verification")
	}
	// Re-verifying the same exact version accepts the new catalog activity.
	if got, ok := c.Get(newer, 100, 5); !ok || got.Name != "old" {
		t.Fatal("exact version missed")
	}
	if _, ok := c.Cached(newer); !ok {
		t.Fatal("verified activity missed")
	}
	// A new version replaces the old one rather than accumulating.
	c.Put(newer, 200, 7, Title{Name: "new"})
	if len(c.entries) != 1 || c.order.Len() != 1 {
		t.Fatal("kept stale version", len(c.entries), c.order.Len())
	}
	if _, ok := c.Get(newer, 100, 5); ok {
		t.Fatal("replaced version hit")
	}
	c.Forget(newer.Key)
	if _, ok := c.Cached(newer); ok || len(c.entries) != 0 || c.order.Len() != 0 {
		t.Fatal("Forget kept entry")
	}
}

func TestTitleCacheEvictsLeastRecentlyUsed(t *testing.T) {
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
		if _, ok := c.Cached(titleReq(id, 1)); !ok {
			t.Fatal("evicted", id)
		}
	}
	if len(c.entries) != 3 || c.order.Len() != 3 {
		t.Fatal("size", len(c.entries), c.order.Len())
	}
}
