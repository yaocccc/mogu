package rpc

import "testing"

func TestNoActiveTurnEnvelope(t *testing.T) {
	const fields = `"code":-32600,"message":"no active turn to steer"`
	for _, tc := range []struct {
		body string
		want bool
	}{
		{fields, true},
		{fields + `,"data":null`, false},
		{fields + `,"extra":true`, false},
		{`"code":-32601,"message":"no active turn to steer"`, false},
		{`"code":-32600,"message":"no active turn to steer "`, false},
	} {
		call := &pendingCall{writing: true, reply: make(chan response, 1)}
		c := Client{next: 1, pending: map[int64]*pendingCall{1: call}}
		if err := c.frame([]byte(`{"id":1,"error":{` + tc.body + `}}`)); err != nil {
			t.Fatal(err)
		}
		if err := (<-call.reply).err; err == nil || err.NoActiveTurnToSteer != tc.want {
			t.Errorf("unexpected classification for %s: %+v", tc.body, err)
		}
	}
	for _, frame := range []string{
		`{"id":1,"error":{"message":"private",` + fields + `}}`,
		`{"id":1,"error":{"code":0,` + fields + `}}`,
		`{"id":2,"id":1,"error":{` + fields + `}}`,
		`{"id":1,"result":null,"error":{` + fields + `}}`,
		`{"id":1,"error":{"code":-32600,"message":null}}`,
	} {
		call := &pendingCall{writing: true, reply: make(chan response, 1)}
		c := Client{next: 1, pending: map[int64]*pendingCall{1: call}}
		if err := c.frame([]byte(frame)); err != ErrProtocol || len(call.reply) != 0 {
			t.Errorf("expected protocol failure without reply for %s: %v", frame, err)
		}
	}
}
