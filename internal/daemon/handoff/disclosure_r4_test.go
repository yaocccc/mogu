package handoff

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestBasicAuthCarriers(t *testing.T) {
	for _, v := range []string{"curl -u one:samplePW host", "curl -uone:samplePW host", "curl --user one:samplePW host", "curl --user=one:samplePW host", "open ftp://one:samplePW@example.test:123/path"} {
		s, ok, _, err := LegacyExportText("user", v)
		require.That(t, err == nil && ok && !strings.Contains(s, "samplePW"), "literal carrier escaped")
	}
	for _, v := range []string{"curl --user='one:two words'", "curl -u one:$VALUE", "https://one:two@odd@host", "curl -u one:samplePW host; repeat samplePW"} {
		s, ok, _, err := LegacyExportText("assistant", v)
		require.That(t, s == "" && !ok && err == UnsafeCredentials, "ambiguous carrier did not fail closed")
	}
	for _, v := range []string{"show -u username", "show -u -u", "curl -u 'username' https://example.test", "email user@example.test", "curl --user someone@example.test host"} {
		s, ok, _, err := LegacyExportText("user", v)
		require.That(t, s == v && ok && err == nil, "ordinary text changed")
	}
}
