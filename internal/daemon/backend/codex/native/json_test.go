package native

import (
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestUniqueNestedKeys(t *testing.T) {
	for _, valid := range []string{
		`[{"a":0},{"a":1,"b":{"A":2}}]`,
		`{"text":"[\\\"a\":{}]","\\":"\\","other":[]}`,
		`{"\u0061":1,"b":2}`,
		strings.Repeat("[", 256) + "0" + strings.Repeat("]", 256),
	} {
		if err := uniqueObjects(t.Context(), []byte(valid)); err != nil {
			t.Errorf("unexpected rejection: %q", valid)
		}
	}
	for _, invalid := range []string{
		`[{"x":{"\u0061":0,"A":1}}]`,
		`{"k":{},"K":true}`, `{"ſtatus":0,"Status":1}`,
		`{"\\":1,"\u005c":0}`, `{"a":[{}],"A":0}`, `{}{}`, `{"a":"\q"}`,
		"{\"a\":\"\xff\"}",
		strings.Repeat("[", 257) + "0" + strings.Repeat("]", 257),
	} {
		if err := uniqueObjects(t.Context(), []byte(invalid)); !errors.Is(err, driver.ErrHistory) {
			t.Errorf("accepted %q: %v", invalid, err)
		}
	}
}
