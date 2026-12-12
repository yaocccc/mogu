//go:build unix

package pi

import (
	"encoding/json"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
	"testing"
)

func TestMultiBackendPiBoundedCompactionMetrics(t *testing.T) {
	f := setup(t)
	write(t, f.file, hdr(f.k.ID, f.cwd), rec("a", "", "before"), json.RawMessage(`{"id":"c","parentId":"a","type":"compaction","summary":"summary"}`), json.RawMessage(`{"id":"m","parentId":"c","type":"custom","customType":"sol-pi-online-context-metrics-v1","data":{"version":1,"compactionId":"c","estimated":true,"beforeTokens":80000,"afterTokens":24000}}`))
	rows, err := f.d.ReadProjectedSpans(t.Context(), f.k, []driver.Span{{After: "a", Through: "c"}, {After: "a", Through: "m"}}, session.SnapshotPreparation{})
	if err != nil || len(rows) != 2 || len(rows[0].Items) != 1 || len(rows[1].Items) != 1 {
		t.Fatal(rows, err)
	}
	m := rows[1].Items[0].Compaction
	if rows[0].Items[0].Compaction != nil || m == nil || m.BeforeTokens != 80000 || m.AfterTokens != 24000 {
		t.Fatal("metrics leaked across a fixed upper bound or were lost", m)
	}
}
