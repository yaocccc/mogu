//go:build linux

package daemon_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/driver/drivertest"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func BenchmarkMultiBackendSubscribedList3000(b *testing.B) {
	cwd := b.TempDir()
	var instances []driver.Instance
	var ds []*drivertest.Fake
	for _, kind := range []string{"pi", "codex"} {
		f := drivertest.New(drivertest.Config{Kind: kind, Namespace: kind, PageSize: 100})
		for i := range 1500 {
			f.Seed(fmt.Sprintf("id-%04d", i), fmt.Sprintf("%s/p%02d", cwd, i%30), "m", []driver.Record{{ID: "m", Role: "user", Text: "cold body"}})
		}
		ds = append(ds, f)
		instances = append(instances, driver.Instance{ID: kind, Kind: kind, Health: driver.Ready, Driver: f})
	}
	reg, err := driver.NewRegistry(instances...)
	require.NoError(b, err)
	f, stop := recoveryDaemon(b, daemon.Config{Token: "secret", Cwd: cwd, StateDir: cwd + "/state", NoPlanUsage: true, Backends: reg})
	defer stop()
	peers := make([]*wire, 20)
	for i := range peers {
		peers[i] = f.connect(b)
		defer peers[i].c.CloseNow()
		peers[i].call("client.enableFeatures", proto.ClientFeatures{Features: []string{"logicalSessionsV1"}}, nil)
	}
	wait := func(pages [2]int) string {
		deadline := time.Now().Add(30 * time.Second)
		for {
			var page proto.SessionsListResult
			observed := [2]int{ds[0].Counts().DiscoveryPages, ds[1].Counts().DiscoveryPages}
			peers[0].call("sessions.list", proto.SessionsListParams{Limit: 1}, &page)
			if observed == pages && len(page.Discovery) == 2 && page.Discovery[0].Complete && page.Discovery[1].Complete && len(page.Sessions) == 1 {
				return page.Sessions[0].LogicalID
			}
			if time.Now().After(deadline) {
				b.Fatal("unexpected shared scan", page.Discovery, ds[0].Counts(), ds[1].Counts())
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	id := wait([2]int{15, 15})
	var h string
	for _, w := range peers {
		opened := callResult[proto.SessionOpened](w, "session.open", proto.SessionOpenParams{LogicalID: id})
		require.That(b, !(h != "" && opened.Session.Session != h), "multiple actors")
		h = opened.Session.Session
		snap := w.snapshot(h)
		require.That(b, len(snap.Items) == 1 && snap.Items[0].Text == "cold body", "cold transcript")
	}
	before := [2]drivertest.Counters{ds[0].Counts(), ds[1].Counts()}
	require.That(b, before[0].HistoryReads+before[1].HistoryReads == 1 && before[0].Opened+before[1].Opened == 0 && before[0].DiscoveryPages+before[1].DiscoveryPages == 30, "duplicated read/scan or acquired writer", before)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		seen := make(map[string]bool, 3000)
		cursor := ""
		for i, w := range peers {
			page := callResult[proto.SessionsListResult](w, "sessions.list", proto.SessionsListParams{Limit: 150, Cursor: cursor})
			require.That(b, len(page.Sessions) == 150 && (page.Next == "") == (i == 19), "wrong page", i, len(page.Sessions), page.Next)
			for _, r := range page.Sessions {
				seen[r.LogicalID] = true
			}
			cursor = page.Next
		}
		require.That(b, len(seen) == 3000, "duplicate rows")
	}
	b.StopTimer()
	require.That(b, ds[0].Counts() == before[0] && ds[1].Counts() == before[1], "stable listing triggered native work")
	// A real external addition and a single explicit refresh from one peer.
	ds[1].Seed("new", cwd, "", nil)
	peers[0].call("sessions.list", proto.SessionsListParams{Refresh: true, Limit: 1}, nil)
	wait([2]int{15 + 15, 15 + 16})
	for _, w := range peers {
		p := callResult[proto.SessionsListResult](w, "sessions.list", proto.SessionsListParams{Cwd: cwd})
		require.That(b, len(p.Sessions) == 1 && p.Sessions[0].NativeID == "new", "refresh not shared")
	}
	for i, d := range ds {
		c := d.Counts()
		require.That(b, c.DiscoveryPages == 30+i && c.HistoryReads == before[i].HistoryReads && c.Opened == 0, c)
	}
	b.ReportMetric(20, "subscribers/op")
	b.ReportMetric(3000, "rows/op")
}
