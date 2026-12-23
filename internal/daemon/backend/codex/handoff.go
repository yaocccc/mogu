package codex

import "github.com/yaocccc/mogu/internal/daemon/driver"

func (d *Driver) PublicRecord(k driver.NativeKey, r driver.Record) bool {
	return k.Kind == "codex" && k.Namespace == d.DiscoveryNamespace() && (r.Role == "user" || r.Role == "assistant")
}
