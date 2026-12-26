package session

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestUserImageProjectionOneRecordOneItem(t *testing.T) {
	t.Parallel()
	raw := json.RawMessage(`[{"type":"text","text":"你照这个图改 [image1]，然后参考这个图 [image2]"},{"type":"image","data":"PRIVATE_FIRST","mimeType":"image/png"},{"type":"image","data":"PRIVATE_SECOND","mimeType":"image/jpeg"}]`)
	r := record{id: "user", msg: message{Role: "user", Content: raw}}
	p := r.project()
	require.Thatf(t, len(p.blocks) == 1, "user record split into %d blocks", len(p.blocks))
	item := p.blocks[0].item
	require.Thatf(t, item.ID == "user/0" && item.Text == "你照这个图改 [image1]，然后参考这个图 [image2]" && len(item.Images) == 2, "wrong projection: %+v", item)
	require.That(t, item.Images[0].Data == "PRIVATE_FIRST" && item.Images[1].MimeType == "image/jpeg", "saved image order/data lost")
	require.That(t, !strings.Contains(item.Text, "PRIVATE_") && string(raw) == string(r.msg.Content), "image leaked or source mutated")
	require.That(t, r.project() == p, "record projection cache lost")
	var state State
	messageBytes, _ := json.Marshal(r.msg)
	entries := []map[string]any{{"id": "user", "type": "message", "message": json.RawMessage(messageBytes)}}
	payload, _ := json.Marshal(map[string]any{"entries": entries, "leafId": "user"})
	require.NoError(t, state.LoadEntries(payload))
	require.That(t, len(state.Items) == 1 && state.MessageCount == 1 && state.Items[0].MessageIndex == 1, "image blocks changed message count")
	require.NoError(t, state.LoadEntries(payload))
	require.That(t, strings.Count(state.Items[0].Text, "[image1]") == 1, "replay duplicated references")
}

func TestLegacyUserImagesKeepInlineOrderAndParagraphs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		content, want string
		count         int
	}{
		{`[{"type":"text","text":"照这个图改"},{"type":"image","data":"one"},{"type":"text","text":"然后参考这个图"},{"type":"image","data":"two"}]`, "照这个图改 [image1] 然后参考这个图 [image2]", 2},
		{`[{"type":"image","data":"one"},{"type":"image","data":"two"}]`, "[image1] [image2]", 2},
		{`[{"type":"text","text":"first\n\nparagraph"},{"type":"text","text":"second"}]`, "first\n\nparagraph\nsecond", 0},
		{`[{"type":"text","text":"[image2] then [image1]"},{"type":"image","data":"one"},{"type":"image","data":"two"}]`, "[image2] then [image1]", 2},
		{`"plain user input"`, "plain user input", 0},
	} {
		text, images := userContent(json.RawMessage(tc.content))
		require.Thatf(t, text == tc.want && len(images) == tc.count, "got %q / %d, want %q / %d", text, len(images), tc.want, tc.count)
		require.That(t, userText(json.RawMessage(tc.content)) == text, "history preview differs from message projection")
	}
	raw := json.RawMessage(`[{"type":"text","text":"tool result"},{"type":"image","data":"PRIVATE"}]`)
	got := blockText(blocks(raw))
	require.Thatf(t, got == "tool result\n[image]", "tool output changed: %q", got)
}
