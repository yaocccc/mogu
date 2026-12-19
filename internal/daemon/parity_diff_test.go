//go:build linux

package daemon_test

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

// Only rewrite allocated values. Never remove a key, fill a missing one,
// replace zero times, or change native payloads. The complete allow-list:
//
// session: per-daemon handle (new and reopened handles stay distinct).
// logicalId, nativeId: catalog and native UUIDs (fork kept distinct).
// cwd: temporary sandbox. file, parentFile: allocated native paths.
// source: selected instance. selectedRoute, activeRoute, routeId: its
// opaque route keys; the two different models retain different labels.
// modified, workingStartedAt, working.started, working.ended,
// dialogs[].created: clocks of the independent test processes.
// dialogs[].id: generated approval handle; native fixture IDs stay literal.
// revision: subscription-local counter; Apply validates every step before
// comparison and history pages must match their requested revision.
// workerTranscript.result.revision: process-wide transcriptRevisions
// allocates a fresh positive serial even across repeated test runs.
//
// In particular item IDs (including live vs persisted IDs), tool IDs,
// bindingEpoch, selectionVersion, operationId, seq and reasons are evidence.
func (p *parityRun) normalized() map[string]any {
	dialogs := map[string]string{}
	var visit func(string, any)
	visit = func(parent string, node any) {
		switch obj := node.(type) {
		case []any:
			for _, v := range obj {
				visit(parent, v)
			}
		case map[string]any:
			for field, v := range obj {
				switch field {
				case "session", "logicalId", "nativeId", "cwd", "file", "parentFile", "source", "selectedRoute", "activeRoute", "routeId":
					if s, ok := v.(string); ok && s != "" && p.aliases[s] != "" {
						obj[field] = p.aliases[s]
					}
				case "modified", "workingStartedAt", "created":
					if n, ok := v.(float64); ok && n > 0 && (field != "created" || parent == "dialogs") {
						obj[field] = "@time"
					}
				case "started", "ended":
					if s, ok := v.(string); ok && parent == "working" {
						if stamp, err := time.Parse(time.RFC3339Nano, s); err == nil && !stamp.IsZero() {
							obj[field] = "@time"
						}
					}
				case "id":
					if id, ok := v.(string); ok && parent == "dialogs" && len(id) == 26 {
						if dialogs[id] == "" {
							dialogs[id] = fmt.Sprintf("@dialog%d", len(dialogs)+1)
						}
						obj[field] = dialogs[id]
					}
				case "revision":
					if n, ok := v.(float64); ok && n > 0 && (obj["meta"] != nil || obj["session"] != nil || parent == "result" && obj["items"] != nil) {
						obj[field] = "@revision"
					}
				case "details", "arguments", "raw":
					continue
				}
				visit(field, v)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(p.out)) {
		visit(name, p.out[name])
	}
	return p.out
}

type parityKey struct{ point, field string }
type parityValues struct{ direct, controller string }
type paritySet map[parityKey]parityValues

// One TSV row may name several explicit checkpoints with the exact same
// difference. There are no wildcards and no update/golden-writing mode.
func readParity(t *testing.T) map[string]paritySet {
	data, err := os.ReadFile("testdata/pi_parity.tsv")
	require.NoError(t, err)
	known := map[string]paritySet{}
	for n, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		if n == 0 {
			require.That(t, line == "场景.检查点\t位置\t直连\tcontroller\t分类\t补齐项或说明", line)
			continue
		}
		f := strings.Split(line, "\t")
		require.Thatf(t, len(f) == 6 && f[1] != "" && f[2] != f[3] && f[5] != "" &&
			(f[4] == "表现形式差异" || f[4] == "功能缺失" && len(f[5]) > 2 && strings.Contains("2345", f[5][:1]) && f[5][1] == ' '),
			"invalid parity row %d: %s", n+1, line)
		for _, scope := range strings.Split(f[0], ",") {
			scenario, point, ok := strings.Cut(scope, ".")
			require.That(t, ok && point != "", scope)
			if known[scenario] == nil {
				known[scenario] = paritySet{}
			}
			key := parityKey{point, f[1]}
			_, exists := known[scenario][key]
			require.That(t, !exists, "duplicate parity entry", scope, key)
			known[scenario][key] = parityValues{f[2], f[3]}
		}
	}
	return known
}

// Keep whole payloads on success vs rejection or different-length lists,
// so a shifted item isn't mistaken for a change to a different message.
func (s paritySet) compare(key parityKey, a, b any) {
	if stringify(a) == stringify(b) {
		return
	}
	am, aMap := a.(map[string]any)
	bm, bMap := b.(map[string]any)
	if aMap && bMap && !(key.field == "reply" && (am["error"] != nil || bm["error"] != nil)) &&
		!strings.HasSuffix(key.field, ".model") && !strings.HasSuffix(key.field, ".stats") && !strings.HasSuffix(key.field, ".working") {
		for k, x := range am {
			y, ok := bm[k]
			child := parityKey{key.point, key.field + "." + k}
			if ok {
				s.compare(child, x, y)
			} else {
				s[child] = parityValues{stringify(x), "—"}
			}
		}
		for k, y := range bm {
			if _, ok := am[k]; !ok {
				s[parityKey{key.point, key.field + "." + k}] = parityValues{"—", stringify(y)}
			}
		}
		return
	}
	as, aList := a.([]any)
	bs, bList := b.([]any)
	if aList && bList && len(as) == len(bs) {
		for i := range as {
			s.compare(parityKey{key.point, fmt.Sprintf("%s[%d]", key.field, i)}, as[i], bs[i])
		}
		return
	}
	s[key] = parityValues{stringify(a), stringify(b)}
}

func checkParity(t *testing.T, name string, a, b map[string]any, want paritySet) {
	got := paritySet{}
	for label, av := range a {
		bv, ok := b[label]
		require.That(t, ok, "missing controller observation", label)
		field, point, ok := strings.Cut(label, ":")
		require.That(t, ok, label)
		got.compare(parityKey{strings.ReplaceAll(point, " ", "-"), field}, av, bv)
	}
	for label := range b {
		_, ok := a[label]
		require.That(t, ok, "missing direct observation", label)
	}
	for key, v := range got {
		if old, ok := want[key]; !ok || v != old {
			t.Errorf("unexpected: %s.%s\t%s\t%s\t%s", name, key.point, key.field, v.direct, v.controller)
		}
	}
	for key, v := range want {
		if got[key] != v {
			t.Errorf("missing: %s.%s\t%s\t%s\t%s", name, key.point, key.field, v.direct, v.controller)
		}
	}
}
