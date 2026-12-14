package plugin

import (
	"strings"
	"unicode/utf8"

	lua "github.com/yuin/gopher-lua"
)

// callEvent runs on the VM worker. Recheck the pinned generation after the
// queue wait, and bind the capability only for the duration of this call.
func (v *vm) callEvent(j job, e *lua.LTable) error {
	fn := v.events[j.event]
	n := j.notice
	if n == nil {
		return v.call(fn, 0, e)
	}
	d := n.host.current.Load()
	if d == nil || d.generation != n.generation {
		return v.call(fn, 0, e)
	}
	data, err := d.dispatcher.Payload(n.event)
	if err != nil {
		return errLua
	}
	payload, err := payloadTable(v.L, data)
	if err != nil {
		return errLua
	}
	if n.host.current.Load() != d {
		return v.call(fn, 0, e)
	}
	e.RawSetString("payload", payload)
	v.config.RawSetString("tg_chat", lua.LString(d.config.chat))
	defer func() {
		v.post = nil
		v.config.RawSetString("tg_chat", lua.LNil)
		e.RawSetString("payload", lua.LNil)
	}()
	v.post = func(method string, value lua.LValue) bool {
		msg, ok := value.(*lua.LTable)
		if !ok || method != "sendMessage" || msg.RawGetString("chat_id") != lua.LString(d.config.chat) {
			return false
		}
		text, ok := msg.RawGetString("text").(lua.LString)
		if !ok || len(text) > 4096*utf8.UTFMax || utf8.RuneCountInString(string(text)) > 4096 || strings.TrimSpace(string(text)) == "" {
			return false
		}
		body, err := encodePostJSON(value)
		if err != nil || n.host.current.Load() != d || v.L.Context().Err() != nil {
			return false
		}
		v.post = nil // one submission per callback, even when the queue is full
		return d.dispatcher.Post(body)
	}
	return v.call(fn, 0, e)
}

// mogu.http.post("sendMessage", {json = object}) reports enqueue success.
// The URL and bot token are never supplied by, or exposed to, Lua.
func (v *vm) httpPost(L *lua.LState) int {
	method, methodOK := L.Get(1).(lua.LString)
	opts, optsOK := L.Get(2).(*lua.LTable)
	ok := v.post != nil && L.GetTop() == 2 && methodOK && optsOK && v.post(string(method), opts.RawGetString("json"))
	L.Push(lua.LBool(ok))
	return 1
}
