package backend

import "github.com/yaocccc/mogu/internal/daemon/driver"

func IndexFormat() driver.IndexFormat {
	policies := make(map[string]driver.IndexPolicy)
	for _, f := range Factories() {
		policies[f.Kind] = f.Index
	}
	return driver.NewIndexFormat(policies)
}

func IndexPolicy(kind string) driver.IndexPolicy {
	f, _ := Lookup(kind)
	return f.Index
}
