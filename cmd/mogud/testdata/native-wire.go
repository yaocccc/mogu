// Linux process probe for native-wire.sh and tests/first-run.sh (sandbox only).
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
	check(slices.Contains(d.Features, proto.FeatureNativeHandoff) == want, d.Features)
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
	ID, NativeID, Source string
	Items                []string
}

func texts(s proto.Snapshot) []string {
	var t []string
	for _, i := range s.Items {
		t = append(t, i.Text)
	}
	return t
}
func (w peer) reopen(id string) proto.Snapshot {
	var o proto.SessionOpened
	w.call("session.open", args{"logicalId": id}, &o)
	s := w.snap(o.Session.Session)
	check(s.Meta.LogicalID == id && s.Meta.ParentLogicalID == "" && s.Meta.NativeID != "", "missing independent native identity")
	return s
}

func (w peer) verify(s saved) {
	snap := w.reopen(s.ID)
	check(snap.Meta.Source == s.Source && snap.Meta.NativeID == s.NativeID && slices.Equal(texts(snap), s.Items), "reopened native history differs")
	for _, item := range snap.Items {
		check(item.SegmentID == "" && item.HistoryGap == "", "unexpected segmented history")
	}
}

func (w peer) submit(h, routeID, id string, v uint64) proto.OperationStatus {
	var op proto.OperationStatus
	w.call("session.submit", proto.SubmitParams{Session: h, LocalRoute: true, RouteID: routeID, OperationID: id, Intent: "next", Text: id, ExpectedSelectionVersion: &v}, &op)
	for op.State != "completed" {
		check(slices.Contains([]string{"accepted", "send_attempting", "queued"}, op.State), op)
		time.Sleep(10 * time.Millisecond)
		w.call("operations.get", args{"operationId": id}, &op)
	}
	return op
}

func (w peer) waitReply(s proto.Snapshot, backend string, turns int) proto.Snapshot {
	// Native history can lag the terminal receipt.
	for deadline := time.Now().Add(5 * time.Second); len(s.Items) < 2*turns && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
		s = w.snap(s.Meta.Session)
	}
	check(s.Meta.Source == backend && len(s.Items) == 2*turns, "wrong native conversation size or owner")
	user, answer := s.Items[len(s.Items)-2], s.Items[len(s.Items)-1]
	check(user.Role == "user" && answer.Role == "assistant" && answer.Text == reply(backend), "missing native question or answer")
	return s
}

func reply(source string) string {
	if source == "cx" || source == "codex" {
		return "fixture answer"
	}
	return "Fixture prompt completed"
}

func checkHandoff(body, first, other string, n int) {
	check(strings.HasPrefix(body, "# Conversation Handoff\n") && strings.Count(body, "# Conversation Handoff") == 1, "absent or nested handoff")
	_, rest, ok := strings.Cut(body, "## Previous Conversation\n\n")
	check(ok, "missing conversation section")
	for i := 1; i < n; i++ {
		src := first
		if i > 10 {
			src = other
		}
		part := fmt.Sprintf("### User\n\n%s-turn-%d\n\n### Assistant\n\n%s\n\n", first, i, reply(src))
		rest, ok = strings.CutPrefix(rest, part)
		check(ok, fmt.Sprint("missing or unordered handoff pair ", i))
	}
	check(rest == fmt.Sprintf("## Current Request\n\n%s-turn-%d", first, n), "wrong latest request")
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
	if phase == "first-run" {
		want, primary := strings.Split(os.Args[2], ","), os.Args[3]
		for _, r := range pv.Routes {
			check(slices.Contains(want, r.BackendID), "unexpected backend "+r.BackendID)
		}
		for _, id := range want {
			check(rs[id] != "", "missing fixture route for "+id)
		}
		check(pv.DefaultRoute != "" && pv.DefaultRoute == rs[primary], "wrong default route for "+primary)
		var o proto.SessionOpened
		w.call("session.new", args{"cwd": root + "/proj", "creationId": "first-session", "routeId": pv.DefaultRoute}, &o)
		s := w.snap(o.Session.Session)
		h := s.Meta.Session
		op := w.submit(h, pv.DefaultRoute, "first-message", s.Meta.SelectionVersion)
		check(op.LogicalID == s.Meta.LogicalID && op.RouteID == pv.DefaultRoute && op.TargetLogicalID == "", "wrong first message receipt")
		s = w.waitReply(w.snap(h), primary, 1)
		check(s.Items[0].Text == "first-message", "wrong first message")
		fmt.Println(primary, "first reply:", s.Items[1].Text)
		return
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
		check(len(seen) == 6 && len(sessions) == 6, "expected two journeys with three native sessions each")
		for _, s := range sessions {
			check(seen[s.ID], "missing native conversation")
			w.verify(s)
		}
		check(slices.Equal(before, writers()), "cold read started writer")
		fmt.Println("cold reopen:", len(sessions), "histories; writer counts unchanged", before)
		return
	}
	check(phase == "hot", phase)
	check(count(cxLog, "action", "model/list") >= 2, "no model pagination")
	check(slices.Equal(writers(), []int{0, 0, 0, 0, 0}), "preview started writer")
	for _, first := range []string{"cx", "pi"} {
		other := "cx"
		if first == other {
			other = "pi"
		}
		var o proto.SessionOpened
		w.call("session.new", args{"cwd": root + "/proj", "creationId": first + "-first", "routeId": rs[first]}, &o)
		s := w.snap(o.Session.Session)
		from := 1
		for n := 1; n <= 18; n++ {
			backend := first
			if n >= 11 && n <= 15 {
				backend = other
			}
			h, v := s.Meta.Session, s.Meta.SelectionVersion
			// A compatibility client can select another backend then switch
			// back without creating anything or changing the next send's owner.
			if n == 10 || n == 15 {
				b := writers()
				away := other
				if backend == other {
					away = first
				}
				for _, to := range []string{away, backend} {
					var pick proto.SelectionResult
					w.call("session.selectRoute", args{"session": h, "routeId": rs[to], "expectedSelectionVersion": v}, &pick)
					v = pick.SelectionVersion
					check(slices.Equal(b, writers()), "selection started writer")
				}
			}
			id := fmt.Sprintf("%s-turn-%d", first, n)
			op := w.submit(h, rs[backend], id, v)
			check(op.LogicalID == s.Meta.LogicalID && op.RouteID == rs[backend], "wrong receipt origin")
			if n == 11 || n == 16 {
				check(op.TargetLogicalID != "" && op.TargetLogicalID != op.LogicalID, "missing new receipt destination")
				s = w.reopen(op.TargetLogicalID)
				from = n
			} else {
				check(op.TargetLogicalID == "", "unexpected new session")
				s = w.snap(h)
			}
			s = w.waitReply(s, backend, n-from+1)
			user := s.Items[len(s.Items)-2]
			if n == 11 || n == 16 {
				checkHandoff(user.Text, first, other, n)
			} else {
				check(user.Text == id, "unnecessary history in ordinary input")
			}
			if n == 10 || n == 15 || n == 18 {
				for _, prev := range sessions {
					check(prev.ID != s.Meta.LogicalID && (prev.Source != backend || prev.NativeID != s.Meta.NativeID), "reused native session")
				}
				sessions = append(sessions, saved{s.Meta.LogicalID, s.Meta.NativeID, backend, texts(s)})
			}
		}
		fmt.Println(first, "10+5+3 verified in three independent sessions")
	}
	for _, s := range sessions {
		w.verify(s)
	}
	check(slices.Equal(writers(), []int{3, 0, 18, 3, 18}), writers())
	save(root+"/hot.json", sessions)
	fmt.Println("native writer counts:", writers())
}
