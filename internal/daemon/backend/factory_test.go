package backend

import (
	"os"
	"strings"
	"testing"
)

// The Go and Web boundary guards discover kinds without importing adapters.
func TestFactoryFiles(t *testing.T) {
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	kinds := make(map[string]bool)
	for _, file := range files {
		name := file.Name()
		kind, ok := strings.CutSuffix(name, ".go")
		if file.Type().IsRegular() && ok && name != "factory.go" && name != "index.go" && !strings.HasSuffix(name, "_test.go") {
			kinds[kind] = true
		}
	}
	for _, f := range Factories() {
		if !kinds[f.Kind] {
			t.Errorf("backend %q needs a root %s.go assembly file for the boundary guards", f.Kind, f.Kind)
		}
		delete(kinds, f.Kind)
	}
	for kind := range kinds {
		t.Errorf("%s.go has no linked backend factory; root files define adapter names for both boundary guards", kind)
	}
}
