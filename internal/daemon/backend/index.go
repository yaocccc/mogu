package backend

import "github.com/yaocccc/mogu/internal/daemon/driver"

// This shared settings certificate table has a historical physical name.
// It belongs to the fixed v10 format, not to any one adapter or instance.
const settingsTableV10 = "pi_applied"

func IndexFormat() driver.IndexFormat {
	policies := make(map[string]driver.IndexPolicy)
	for _, f := range Factories() {
		policies[f.Kind] = f.Index
	}
	return driver.NewIndexFormat(settingsTableV10, policies)
}

func IndexPolicy(kind string) driver.IndexPolicy {
	f, _ := Lookup(kind)
	return f.Index
}
