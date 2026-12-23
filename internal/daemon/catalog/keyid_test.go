package catalog

import (
	"encoding/json"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestKeyIDMatchesJSONMarshal(t *testing.T) {
	cases := []driver.NativeKey{
		{Kind: "demo", Namespace: "ns", ID: "00000001", Discriminator: "1.2:00000001.jsonl"},
		{Kind: "a", Namespace: "b", ID: "c", Discriminator: ""},
		{Kind: "k", Namespace: "n/s", ID: `quote"slash\`, Discriminator: "d"},
		{Kind: "k", Namespace: "html<>&", ID: "id", Discriminator: "d"},
		{Kind: "k", Namespace: "ctrl\n\t\x1f", ID: "id", Discriminator: "d"},
		{Kind: "k", Namespace: "utf8-中文", ID: "id-\u2028-\u2029", Discriminator: "é"},
	}
	for _, k := range cases {
		wantBytes, err := json.Marshal([4]string{k.Kind, k.Namespace, k.ID, k.Discriminator})
		require.NoError(t, err)
		want := string(wantBytes)
		got := keyID(k)
		require.Thatf(t, got == want, "keyID(%+v) = %q, want %q", k, got, want)
		require.Thatf(t, keyIDEqual(k, want), "keyIDEqual(%+v, %q) = false", k, want)
		require.Thatf(t, !keyIDEqual(k, want+" "), "keyIDEqual accepted trailing space")
		require.Thatf(t, !keyIDEqual(k, " "+want), "keyIDEqual accepted leading space")
		if len(want) > 4 {
			mut := want[:len(want)-3] + "X" + want[len(want)-2:]
			if mut != want {
				require.Thatf(t, !keyIDEqual(k, mut), "keyIDEqual accepted mutated %q for %q", mut, want)
			}
		}
	}
}
