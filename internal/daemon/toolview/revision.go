package toolview

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// UsageRevision scopes history receipts to one driver's winning projections.
// An empty revision preserves receipts for the unmodified legacy reader.
func (r *Registry) UsageRevision(driver string) string {
	if r == nil {
		return ""
	}
	return r.usageRevisions[driver]
}

func usageRevisions(templates map[string]*Template) map[string]string {
	rules := make(map[string]map[string]any)
	for key, t := range templates {
		u := t.root
		if u.get("final") != nil {
			driver, _, _ := strings.Cut(key, ":")
			if rules[driver] == nil {
				rules[driver] = make(map[string]any)
			}
			// Live and final share evaluation and output limits.
			projection := revisionValue(u).(map[string]any)
			for _, k := range []string{"driver", "tool", "when"} {
				delete(projection, k)
			}
			rules[driver][key] = [2]any{revisionValue(t.root.get("when")), projection}
		}
	}
	revisions := make(map[string]string, len(rules))
	for driver, projections := range rules {
		// Marshal sorts object keys. Bump the version for changes to projection semantics.
		data, _ := json.Marshal(projections) // only validated JSON values
		revisions[driver] = fmt.Sprintf("%s-usage-v1:%x", driver, sha256.Sum256(data))
	}
	return revisions
}

// Preserve array order and exact JSON numbers, not declaration formatting.
func revisionValue(n *node) any {
	switch {
	case n == nil:
		return nil
	case n.obj != nil:
		obj := make(map[string]any, len(n.obj))
		for k, v := range n.obj {
			obj[k] = revisionValue(v)
		}
		return obj
	case n.list != nil:
		list := make([]any, len(n.list))
		for i, v := range n.list {
			list[i] = revisionValue(v)
		}
		return list
	default:
		return n.scalar
	}
}
