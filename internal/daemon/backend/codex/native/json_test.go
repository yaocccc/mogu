package native

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestUniqueNestedKeys(t *testing.T) {
	t.Parallel()
	for _, valid := range []string{
		`[{"a":0},{"a":1,"b":{"A":2}}]`,
		`{"text":"[\\\"a\":{}]","\\":"\\","other":[]}`,
		`{"\u0061":1,"b":2}`,
		strings.Repeat("[", 256) + "0" + strings.Repeat("]", 256),
	} {
		var dst any
		if err := DecodeUnique(t.Context(), json.RawMessage(valid), &dst); err != nil {
			t.Errorf("unexpected rejection: %q: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		`[{"x":{"\u0061":0,"A":1}}]`,
		`{"k":{},"K":true}`, `{"ſtatus":0,"Status":1}`,
		`{"\\":1,"\u005c":0}`, `{"a":[{}],"A":0}`, `{}{}`, `{"a":"\q"}`,
		"{\"a\":\"\xff\"}",
		strings.Repeat("[", 257) + "0" + strings.Repeat("]", 257),
	} {
		var dst any
		if err := DecodeUnique(t.Context(), json.RawMessage(invalid), &dst); !errors.Is(err, driver.ErrHistory) {
			t.Errorf("accepted %q: %v", invalid, err)
		}
	}
}
