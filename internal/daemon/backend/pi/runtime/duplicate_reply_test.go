package runtime

import (
	"errors"
	"testing"
)

func TestConflictingReceiptEnvelope(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		`{"type":"response","id":"a","command":"prompt","success":true,"success":false}`,
		`{"type":"response","id":"a","command":"prompt","success":false,"Success":true}`,
		`{"type":"response","id":"a","command":"prompt","success":true,"data":null,"data":{"disposition":"handled"}}`,
		`{"type":"response","id":"a","id":"b","command":"prompt","success":true}`,
		`{"type":"response","id":"a","command":"abort","command":"prompt","success":true}`,
	} {
		r := decodeReply([]byte(raw), "prompt")
		if _, rejected := errors.AsType[*ResponseError](r.err); r.err == nil || rejected {
			t.Errorf("conflicting evidence classified as success or rejection: %s", raw)
		}
	}
}
