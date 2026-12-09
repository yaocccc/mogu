package render

import (
	"fmt"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/extensionapi"
	"github.com/yaocccc/mogu/internal/view"
)

// The same ToolID survives a partial result, a late replacement, then a
// branch refresh. Hold an older layout open inside a hostile card provider.
func TestNativePayloadVersionsInConcurrentLayout(t *testing.T) {
	var state proto.Snapshot
	branch := func(value string) {
		t.Helper()
		next := view.Item{ID: "t", Role: "tool", ToolName: "example", Text: "ok", HasResult: true, Arguments: []byte(fmt.Sprintf(`{"arg":%q}`, value)), Details: []byte(fmt.Sprintf(`{"result":%q}`, value))}
		if err := state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{next}}}); err != nil {
			t.Fatal(err)
		}
	}
	branch("left")
	old := state.Items[0].LayoutSnapshot()
	entered, release, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var c TranscriptCache
		views := &ToolViews{Layout: func(_ extensionapi.CardHost, it view.Item, _ config.Theme, _ extensionapi.CardOptions, _ int) ([]string, []extensionapi.Block, bool) {
			close(entered)
			<-release
			it.Arguments[0] = 'X'
			it.Details[0] = 'X'
			return []string{"mutated private view"}, nil, true
		}}
		c.Transcript([]view.Item{old}, testTheme(), Options{Width: 80, Tools: views, ExpandTools: true})
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("card provider not called")
	}
	original := state.Items[0]
	branch("right")
	close(release)
	<-done
	for _, check := range []struct {
		item  view.Item
		value string
	}{{original, "left"}, {old.MaterializeLayoutJSON(), "left"}, {state.Items[0].LayoutSnapshot().MaterializeLayoutJSON(), "right"}} {
		if string(check.item.Arguments) != fmt.Sprintf(`{"arg":%q}`, check.value) || string(check.item.Details) != fmt.Sprintf(`{"result":%q}`, check.value) {
			t.Fatalf("aliased/stale version: %s %s", check.item.Arguments, check.item.Details)
		}
	}
	// The public RawMessages can themselves be retained/mutated by an extension
	// while the immutable layout input remains the native projection version.
	state.Items[0].Arguments[0] = 'x'
	if got := state.Items[0].LayoutSnapshot().MaterializeLayoutJSON(); got.Arguments[0] != '{' {
		t.Fatal("mutable view reached native layout version")
	}
	var versions []view.Item
	for n := 1; n <= 3; n++ {
		err := state.Apply(proto.Patch{Revision: state.Revision + 1, Items: &proto.ItemsPatch{Items: []view.Item{{ID: "t", Arguments: []byte(`{"x":1}`), Details: []byte(fmt.Sprintf(`{"n":%d}`, n))}}}})
		if err != nil {
			t.Fatal(err)
		}
		versions = append(versions, state.Items[0].LayoutSnapshot())
	}
	for n, it := range versions {
		it = it.MaterializeLayoutJSON()
		if string(it.Arguments) != `{"x":1}` || string(it.Details) != fmt.Sprintf(`{"n":%d}`, n+1) {
			t.Fatal("lost/inherited wrong field version", string(it.Arguments), string(it.Details))
		}
	}
}
