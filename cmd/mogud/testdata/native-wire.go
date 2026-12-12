// Linux process integration probe. Run with native-wire.sh (never on a personal daemon).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
)

type args = map[string]any
type peer struct {
	*client.Client
	ctx context.Context
}

func must(e error) {
	if e != nil {
		panic(e)
	}
}
func check(ok bool, msg any) {
	if !ok {
		panic(fmt.Sprint(msg))
	}
}
func (w peer) call(m string, p any, out any) {
	if e := w.Call(w.ctx, m, p, out); e != nil {
		panic(fmt.Sprintf("%s: %v", m, e))
	}
}
func (w peer) negotiate(want bool) {
	var d proto.DaemonInfo
	w.call("daemon.info", nil, &d)
	check(slices.Contains(d.Features, proto.FeatureModelRoutes) == want, d.Features)
	var f proto.ClientFeatures
	w.call("client.enableFeatures", proto.ClientFeatures{Features: []string{proto.FeatureLogicalSessions, proto.FeatureModelRoutes}}, &f)
	check(slices.Contains(f.Features, proto.FeatureModelRoutes) == want, f)
}
func (w peer) snap(h string) proto.Snapshot {
	var s proto.Snapshot
	w.call("session.subscribe", args{"session": h}, &s)
	return s
}
func read(path string, out any) { b, e := os.ReadFile(path); must(e); must(json.Unmarshal(b, out)) }
func save(path string, data any) {
	b, e := json.Marshal(data)
	must(e)
	if filepath.Base(path) == "fixture.json" {
		f, err := os.CreateTemp(filepath.Dir(path), ".fixture-*")
		must(err)
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		closeErr := f.Close()
		must(err)
		must(closeErr)
		must(os.Rename(f.Name(), path))
		return
	}
	must(os.WriteFile(path, b, 0600))
}

type saved struct {
	ID    string
	Items []string
}

func texts(s proto.Snapshot) []string {
	var t []string
	for _, i := range s.Items {
		t = append(t, i.Text)
	}
	return t
}
func count(path, k, v string) int {
	b, e := os.ReadFile(path)
	if os.IsNotExist(e) {
		return 0
	}
	must(e)
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		var row args
		must(json.Unmarshal([]byte(line), &row))
		if row[k] == v {
			n++
		}
	}
	return n
}
func main() {
	root := os.Getenv("MOGU_E2E")
	check(filepath.Dir(root) == "/tmp" && strings.HasPrefix(filepath.Base(root), "mogu-e2e.") && os.Getenv("HOME") == root+"/home" && os.Getenv("MOGU_STATE_DIR") == root+"/state", "not sandbox")
	e, err := endpoint.Read(root + "/state")
	must(err)
	check(filepath.Dir(e.Socket) == root+"/state", "not sandbox socket")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	dial := func() peer {
		c, err := client.DialLocal(ctx, e.URL, e.Token, e.Socket)
		must(err)
		go func() {
			for range c.Events() {
			}
		}()
		return peer{c, ctx}
	}
	w := dial()
	defer w.Close()
	phase := os.Args[1]
	w.negotiate(phase != "disabled")
	if phase == "disabled" {
		check(w.Call(ctx, "session.new", args{"cwd": root + "/proj"}, nil) != nil, "implicit Pi on empty registry")
		return
	}
	var pv proto.ModelsPreviewResult
	w.call("models.preview", args{"cwd": root + "/proj"}, &pv)
	rs := map[string]string{}
	for _, r := range pv.Routes {
		check(r.BackendID != "broken", "failed instance leaked a route")
		if r.Model == "fixture-model" || r.Model == "codex-fixture" {
			rs[r.BackendID] = r.RouteID
		}
	}
	if phase == "auto" {
		check(len(rs) == 2 && rs["pi"] != "" && rs["codex"] != "" && pv.DefaultRoute == rs["pi"], "automatic backend discovery with Pi as default")
		return
	}
	if phase == "pi-only" {
		check(len(rs) == 1 && rs["pi"] != "", "default Pi routes")
		legacy := dial()
		defer legacy.Close()
		var o proto.SessionOpened
		legacy.call("session.new", args{"cwd": root + "/proj"}, &o)
		h := o.Session.Session
		legacy.snap(h)
		legacy.call("session.prompt", args{"session": h, "text": "legacy request"}, nil)
		// A prompt ACK does not certify discovery/identity publication.
		for {
			var list proto.SessionsListResult
			w.call("sessions.list", args{"cwd": root + "/proj"}, &list)
			if slices.ContainsFunc(list.Sessions, func(v proto.SessionSummary) bool {
				return v.File == o.Session.File && v.NativeID != "" && v.LogicalID != ""
			}) {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		legacy.call("session.open", args{"file": o.Session.File}, &o)
		check(h == o.Session.Session, "Pi file reopened under different writer")
		check(slices.Contains(texts(legacy.snap(h)), "legacy request"), "legacy Pi submit not readable")
		fmt.Println("Pi only: legacy create, prompt and file reopen")
		return
	}
	check(rs["cx"] != "", "no Codex route")
	cxLog := root + "/codex/fixture-counts.jsonl"
	piLog := root + "/wire.jsonl"
	writers := func() []int {
		return []int{count(cxLog, "action", "create"), count(cxLog, "action", "thread/resume"), count(cxLog, "action", "turn/start"), count(piLog, "kind", "start"), count(piLog, "kind", "settings_at_prompt")}
	}
	if phase == "codex-only" {
		check(rs["pi"] == "", "implicit Pi catalog")
		legacy := dial()
		defer legacy.Close()
		check(legacy.Call(ctx, "session.new", args{"cwd": root + "/proj"}, nil) != nil, "implicit Pi writer")
		var o proto.SessionOpened
		w.call("session.new", args{"cwd": root + "/proj", "creationId": "cx-only", "routeId": rs["cx"]}, &o)
		check(o.Session.File == "" && o.Session.LogicalID != "", o.Session)
		save(root+"/codex/fixture.json", args{"pageSize": 1, "approvalBeforeAck": true, "requests": []string{"command"}})
		h := o.Session.Session
		m := w.snap(h).Meta
		second := dial()
		defer second.Close()
		second.negotiate(true)
		second.snap(h)
		submitted := make(chan error, 1)
		go func() {
			submitted <- w.Call(ctx, "session.submit", args{"session": h, "operationId": "approval-before-ack", "routeId": rs["cx"], "intent": "next", "expectedSelectionVersion": m.SelectionVersion, "text": "demo action"}, nil)
		}()
		var d proto.Dialog
		for {
			s := second.snap(h)
			if len(s.Meta.Dialogs) == 1 {
				d = s.Meta.Dialogs[0]
				break
			}
			select {
			case e := <-submitted:
				panic(fmt.Sprint("no pre-ACK dialog: ", e))
			default:
			}
			time.Sleep(10 * time.Millisecond)
		}
		check(d.Method == "confirm" && strings.Contains(d.Message, "fixture action"), d.Method)
		yes := true
		answer := proto.DialogResponse{Session: h, Dialog: d.ID, BindingEpoch: &d.BindingEpoch, Confirmed: &yes}
		results := make(chan error, 2)
		for _, p := range []peer{w, second} {
			go func() { results <- p.Call(ctx, "session.dialog", answer, nil) }()
		}
		a, b := <-results, <-results
		check((a == nil) != (b == nil), "approval race did not have one winner")
		must(<-submitted)
		check(count(cxLog, "action", "command-accepted") == 1 && count(cxLog, "action", "unexpected-answer") == 0, "incorrect native response count")
		fmt.Println("Codex only: one native command approval before submit ACK")
		return
	}
	check(rs["pi"] != "", "no Pi route")
	var sessions []saved
	if phase == "cold" {
		before := writers()
		read(root+"/hot.json", &sessions)
		var page proto.SessionsListResult
		cursor := ""
		seen := map[string]bool{}
		for {
			page = proto.SessionsListResult{}
			w.call("sessions.list", args{"cwd": root + "/proj", "limit": 1, "cursor": cursor}, &page)
			check(len(page.Sessions) == 1, "unexpected page size")
			id := page.Sessions[0].LogicalID
			check(id != "" && !seen[id], "duplicate or missing logical ID")
			seen[id] = true
			cursor = page.Next
			if cursor == "" {
				break
			}
		}
		check(len(seen) == len(sessions), "mixed native members appeared independently")
		for _, s := range sessions {
			check(seen[s.ID], "missing mixed conversation")
			var o proto.SessionOpened
			w.call("session.open", args{"logicalId": s.ID}, &o)
			check(reflect.DeepEqual(texts(w.snap(o.Session.Session)), s.Items), "cold history differs")
		}
		check(reflect.DeepEqual(before, writers()), "cold read started writer")
		fmt.Println("cold reopen:", len(sessions), "histories; writer counts unchanged", before)
		return
	}
	check(phase == "hot", phase)
	check(count(cxLog, "action", "model/list") >= 2, "no model pagination")
	check(reflect.DeepEqual(writers(), []int{0, 0, 0, 0, 0}), "preview started writer")
	for _, first := range []string{"cx", "pi"} {
		other := "cx"
		if first == other {
			other = "pi"
		}
		var o proto.SessionOpened
		w.call("session.new", args{"cwd": root + "/proj", "creationId": first + "-first", "routeId": rs[first]}, &o)
		h := o.Session.Session
		s := w.snap(h)
		v := s.Meta.SelectionVersion
		for n := 1; n <= 18; n++ {
			backend := first
			if n >= 11 && n <= 15 {
				backend = other
			}
			if n == 11 || n == 16 {
				var pick proto.SelectionResult
				b := writers()
				w.call("session.selectRoute", args{"session": h, "routeId": rs[backend], "expectedSelectionVersion": v}, &pick)
				check(reflect.DeepEqual(b, writers()), "selection started writer")
				v = pick.SelectionVersion
			}
			id := fmt.Sprintf("%s-turn-%d", first, n)
			var op proto.OperationStatus
			w.call("session.submit", args{"session": h, "routeId": rs[backend], "operationId": id, "intent": "next", "text": id, "expectedSelectionVersion": v}, &op)
			for {
				w.call("operations.get", args{"operationId": id}, &op)
				if op.State == "completed" {
					break
				}
				check(slices.Contains([]string{"accepted", "send_attempting", "queued"}, op.State), op)
				time.Sleep(10 * time.Millisecond)
			}
		}
		w.call("session.open", args{"logicalId": s.Meta.LogicalID}, &o)
		// Reopening a handle that owns a writer joins its live projection; the
		// last finished turn is confirmed from native history asynchronously.
		var items []string
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			s = w.snap(h)
			if items = texts(s); len(items) >= 36 || time.Now().After(deadline) {
				break
			}
		}
		check(len(items) == 36, fmt.Sprint("item count ", len(items)))
		for n := 0; n < 18; n++ {
			check(items[2*n] == fmt.Sprintf("%s-turn-%d", first, n+1), fmt.Sprintf("%s: input %d", first, n+1))
			check(items[2*n+1] == "fixture answer" || items[2*n+1] == "Fixture prompt completed", "missing answer")
		}
		sessions = append(sessions, saved{s.Meta.LogicalID, items})
		fmt.Println(first, "10+5+3 verified")
	}
	check(reflect.DeepEqual(writers(), []int{2, 1, 18, 3, 18}), writers())
	save(root+"/hot.json", sessions)
	fmt.Println("native writer counts:", writers())
}
