package daemon

import (
	"strings"
	"testing"
)

func TestPluginPanelBounds(t *testing.T) {
	block := func(b string) string {
		return `{"title":"x","tabs":[{"title":"y","blocks":[` + b + `]}]}`
	}
	for _, bad := range []string{
		`{}`, `{"title":"x","tabs":[{"title":"y"}]}`,
		`{"title":"x","tabs":[{"title":"y","items":[{"title":"empty"}]}]}`,
		block(`{"kind":"heading","text":"\u001b[31m"}`),
		block(`{"kind":"text","text":"` + strings.Repeat("界", 2731) + `"}`),
		block(`{"kind":"meter","text":"usage","value":1.01}`),
		block(`{"kind":"table","rows":[["one","two"],["one"]]}`),
		block(`{"kind":"table","rows":[["1","2","3","4","5","6","7"]]}`),
		block(strings.Repeat(`{"kind":"text"},`, 64) + `{"kind":"text"}`),
		block(`{"kind":"heading","text":"` + strings.Repeat("x", 257) + `"}`),
		block(`{"kind":"text","text":"ok","rows":[["not a table"]]}`),
	} {
		if _, err := decodePanel(bad); err == nil {
			t.Fatalf("accepted bad panel: %.160s", bad)
		}
	}
	if _, err := decodePanel(block(`{"kind":"text","text":"界\n\ttext","extra":"ignored"}`)); err != nil {
		t.Fatal(err)
	}
}
