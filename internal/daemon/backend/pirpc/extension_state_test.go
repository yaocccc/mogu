package pirpc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	rpc "github.com/yaocccc/mogu/internal/daemon/runtime"
	"github.com/yaocccc/mogu/internal/require"
)

type stateCaller func(context.Context, string, any) (json.RawMessage, error)

func (f stateCaller) CallExtension(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return f(ctx, method, params)
}

func statePush(t *testing.T, state string) UIUpdate {
	t.Helper()
	raw, err := json.Marshal(map[string]string{
		"type":    "extension_ui_request",
		"method":  "notify",
		"message": `pi-goui:event:v1:{"name":"extension.state.changed","data":` + state + `}`,
	})
	require.NoError(t, err)
	return DecodeUI(raw, time.Time{})
}

func TestExtensionStateReadAndPush(t *testing.T) {
	ctx := context.Background()
	key := "Demo.progress_1-" + strings.Repeat("a", 48)
	for _, data := range []string{
		`{"value":"[}\\\"","numeric":9007199254740993,"children":[{},null]}`,
		`null`,
		`{"x":"` + strings.Repeat("a", (16<<10)-8) + `"}`,
		`{"x":` + strings.Repeat("[", 31) + strings.Repeat("]", 31) + `}`,
	} {
		raw := json.RawMessage(fmt.Sprintf(`{"key":%q,"revision":9007199254740991,"data":%s}`, key, data))
		get := stateCaller(func(got context.Context, method string, params any) (json.RawMessage, error) {
			body, err := json.Marshal(params)
			require.Thatf(t, err == nil && got == ctx && method == "extension.state.get" && string(body) == `{"key":"`+key+`"}`, "unexpected extension request %s %s", method, body)
			return raw, nil
		})
		view, err := ReadExtensionState(ctx, get, key)
		require.NoError(t, err)
		push := statePush(t, string(raw))
		require.Thatf(t, push.Extension != nil && push.Notice == nil, "expected only an extension update: %+v", push)
		clear(raw)
		for _, state := range []ExtensionState{view, *push.Extension} {
			require.That(t, state.Key == key && state.Revision == 1<<53-1 && string(state.Data) == data, "wrong state or aliased input")
		}
	}
}

func TestExtensionStateRejectsInvalidPayloads(t *testing.T) {
	for _, raw := range []string{
		`{`, `null`, `{}`, `{"key":"demo","revision":1}`, `{"key":"demo","data":{}}`,
		`{"key":"demo","revision":0,"data":{}}`, `{"key":"demo","revision":-1,"data":{}}`,
		`{"key":"demo","revision":1.5,"data":{}}`, `{"key":"demo","revision":"1","data":{}}`,
		`{"key":"demo","revision":9007199254740992,"data":{}}`,
		`{"key":"demo","revision":1,"data":"secret"}`, `{"key":"demo","revision":1,"data":[]}`,
		`{"key":"demo","revision":1,"data":false}`, `{"key":"demo","revision":1,"data":1}`,
		`{"key":"demo","revision":1,"data":{"x":"` + strings.Repeat("a", (16<<10)-7) + `"}}`,
		`{"key":"demo","revision":1,"data":{"n":` + strings.Repeat("[", 32) + strings.Repeat("]", 32) + `}}`,
	} {
		get := stateCaller(func(context.Context, string, any) (json.RawMessage, error) { return []byte(raw), nil })
		if _, err := ReadExtensionState(t.Context(), get, "demo"); err == nil || strings.Contains(err.Error(), "secret") {
			t.Errorf("invalid snapshot: %.80s, err %v", raw, err)
		}
		if u := statePush(t, raw); u.Extension != nil || u.Notice != nil {
			t.Errorf("invalid state push published: %.80s", raw)
		}
	}
}

func TestExtensionStateKeysAndErrors(t *testing.T) {
	for _, key := range []string{"", "_private", "4test", "demo/a", "demo\n", "demo.中", strings.Repeat("a", 65)} {
		get := stateCaller(func(context.Context, string, any) (json.RawMessage, error) {
			t.Fatal("invalid key sent to backend")
			return nil, nil
		})
		if _, err := ReadExtensionState(t.Context(), get, key); err == nil {
			t.Errorf("accepted request key %q", key)
		}
		if u := statePush(t, fmt.Sprintf(`{"key":%q,"revision":1,"data":{}}`, key)); u.Extension != nil || u.Notice != nil {
			t.Errorf("accepted push key %q", key)
		}
	}
	for _, cause := range []error{nil, errors.New("secret"), &rpc.ExtensionError{Code: "unavailable", Message: "secret"}} {
		get := stateCaller(func(context.Context, string, any) (json.RawMessage, error) {
			return []byte(`{"key":"secret","revision":1,"data":{}}`), cause
		})
		_, err := ReadExtensionState(t.Context(), get, "demo")
		require.Thatf(t, err != nil && !strings.Contains(err.Error(), "secret") && errors.Is(err, rpc.ErrExtensionUnavailable) == errors.Is(cause, rpc.ErrExtensionUnavailable), "mismatched key or untrusted error not handled: %v", err)
	}
}
