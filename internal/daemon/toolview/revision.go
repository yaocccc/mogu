package toolview

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
)

// PiUsageRevision scopes history receipts to the winning Pi projections.
// An empty revision preserves receipts for the unmodified legacy reader.
func (r *Registry) PiUsageRevision() string {
	if r == nil {
		return ""
	}
	return r.piUsageRevision
}

func piUsageRevision(templates map[string]*Template) string {
	rules := make(map[string]any)
	for key, t := range templates {
		if !strings.HasPrefix(key, "pi:") {
			continue
		}
		u := t.root
		if u.get("final") != nil {
			// Live and final share evaluation and output limits.
			projection := revisionValue(u).(map[string]any)
			for _, k := range []string{"driver", "tool", "when"} {
				delete(projection, k)
			}
			rules[key] = [2]any{revisionValue(t.root.get("when")), projection}
		}
	}
	if len(rules) == 0 {
		return ""
	}
	// Marshal sorts object keys. Bump the version for changes to projection semantics.
	data, _ := json.Marshal(rules) // only validated JSON values
	return fmt.Sprintf("pi-usage-v1:%x", sha256.Sum256(data))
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
