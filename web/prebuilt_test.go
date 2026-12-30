//go:build !web && !noweb

package web

import (
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// Exercise the same path as go install, without Node or a local dist/.
func TestPrebuiltWeb(t *testing.T) {
	get := func(path string) string {
		t.Helper()
		w := httptest.NewRecorder()
		UI.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("%s: HTTP %d, %d bytes", path, w.Code, w.Body.Len())
		}
		return w.Body.String()
	}
	index := get("/")
	if !strings.Contains(index, `<meta name="mogu-hosted">`) {
		t.Fatal("missing hosted page marker")
	}
	links := regexp.MustCompile(`(?:src|href)="\.(/assets/[^"]+)"`).FindAllStringSubmatch(index, -1)
	if len(links) == 0 {
		t.Fatal("no embedded Web assets referenced")
	}
	for _, link := range links {
		get(link[1])
	}
}
