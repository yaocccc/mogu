package handoff

import (
	"strings"
	"testing"
)

func TestBasicAuthCarriers(t *testing.T) {
	for _, v := range []string{"curl -u one:samplePW host", "curl -uone:samplePW host", "curl --user one:samplePW host", "curl --user=one:samplePW host", "open ftp://one:samplePW@example.test:123/path"} {
		s, ok, _, err := ExportText("user", v)
		if err != nil || !ok || strings.Contains(s, "samplePW") {
			t.Fatal("literal carrier escaped")
		}
	}
	for _, v := range []string{"curl --user='one:two words'", "curl -u one:$VALUE", "https://one:two@odd@host", "curl -u one:samplePW host; repeat samplePW"} {
		s, ok, _, err := ExportText("assistant", v)
		if s != "" || ok || err != UnsafeCredentials {
			t.Fatal("ambiguous carrier did not fail closed")
		}
	}
	for _, v := range []string{"show -u username", "show -u -u", "curl -u 'username' https://example.test", "email user@example.test", "curl --user someone@example.test host"} {
		s, ok, _, err := ExportText("user", v)
		if s != v || !ok || err != nil {
			t.Fatal("ordinary text changed")
		}
	}
}
