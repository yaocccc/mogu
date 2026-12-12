package handoff

import (
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestR5CurlCredentialScope(t *testing.T) {
	for _, arg := range []string{"-su", "-sSu", "-Lu", "-#su", "--user"} {
		for _, separator := range []string{" ", " \\\n  "} {
			v := "run /usr/bin/curl " + arg + separator + "name:fixturePW host"
			got, ok, _, err := LegacyExportText("user", v)
			require.Thatf(t, err == nil && ok && got == strings.Replace(v, "name:fixturePW", "[redacted]", 1), "missed %s", arg)
		}
	}
	for _, v := range []string{"curl -su 'name:two words' host", "curl -sSuname:$VALUE host", "curl -su $USERPASS", "curl '-Lu' name:words host", "curl -s\"u\" name:words host", "curl -su name:one&two", "curl -su name:first host; echo first"} {
		s, ok, _, err := LegacyExportText("assistant", v)
		require.That(t, err == UnsafeCredentials && s == "" && !ok, "ambiguous operand allowed", v)
	}
	for _, v := range []string{"git push -u origin main", "git push -u https://example.test/repo main", "git --user demo:value", "sort -u", "curl example.test;git push -u https://example.test/repo main", "curl example.test\nsort -u", "curl -Xuser:fixture-method host"} {
		s, ok, _, err := LegacyExportText("user", v)
		require.That(t, err == nil && s == v && ok, "unrelated option changed", v)
	}
}
