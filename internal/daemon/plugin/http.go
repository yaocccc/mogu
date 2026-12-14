package plugin

import lua "github.com/yuin/gopher-lua"

// Recheck the turn's subscription after the queue wait. Only this event
// callback may post; retaining the API for a command or render grants nothing.
func (v *vm) callEvent(j job, e *lua.LTable) error {
	fn, n := v.events[j.event], j.notice
	if n == nil {
		return v.call(fn, 0, e)
	}
	d := n.delivery(v.id, j.event)
	if d == nil {
		return v.call(fn, 0, e)
	}
	data, err := n.payload()
	if err != nil {
		return errLua
	}
	payload, err := payloadTable(v.L, data)
	if err != nil {
		return errLua
	}
	if n.delivery(v.id, j.event) != d {
		return v.call(fn, 0, e)
	}
	e.RawSetString("payload", payload)
	defer func() {
		v.post = nil
		e.RawSetString("payload", lua.LNil)
	}()
	v.post = func(url string, value lua.LValue) bool {
		body, err := encodePostJSON(value)
		if err != nil || n.delivery(v.id, j.event) != d || v.L.Context().Err() != nil {
			return false
		}
		v.post = nil // one submission per callback, even when the queue is full
		return d.dispatcher.Post(url, body)
	}
	return v.call(fn, 0, e)
}

// mogu.http.post(url, {json = object}) reports enqueue success, not delivery.
func (v *vm) httpPost(L *lua.LState) int {
	url, urlOK := L.Get(1).(lua.LString)
	opts, optsOK := L.Get(2).(*lua.LTable)
	ok := v.post != nil && L.GetTop() == 2 && urlOK && optsOK && v.post(string(url), opts.RawGetString("json"))
	L.Push(lua.LBool(ok))
	return 1
}
