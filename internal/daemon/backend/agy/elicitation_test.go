package agy

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestParseElicitationPreservesOrderAndTypes(t *testing.T) {
	raw := json.RawMessage(`{
		"sessionId": "s1",
		"toolCallId": "tc1",
		"mode": "form",
		"message": "Configure project",
		"requestedSchema": {
			"type": "object",
			"properties": {
				"zeta": {"type": "string", "title": "Zeta", "enum": ["z1", "z2"], "enumNames": ["One", "Two"]},
				"alpha": {"type": "array", "title": "Alpha", "items": {"anyOf": [{"const": "a", "title": "Opt A", "description": "Desc A"}, {"const": "b", "title": "Opt B"}, {"type": "string"}]}, "default": ["a"]},
				"flag": {"type": "boolean", "title": "Flag", "default": false},
				"note": {"type": "string", "title": "Note", "minLength": 2, "maxLength": 10}
			},
			"required": ["zeta", "alpha", "flag"]
		}
	}`)
	spec, err := parseElicitation(raw)
	require.NoError(t, err)
	require.That(t, spec.sessionID == "s1" && spec.toolCallID == "tc1" && len(spec.fields) == 4, spec)
	require.That(t, spec.fields[0].key == "zeta" && spec.fields[1].key == "alpha" && spec.fields[2].key == "flag" && spec.fields[3].key == "note", spec.fields)
	require.That(t, spec.items[0].NoCustom && !spec.items[0].Optional, spec.items[0])
	require.That(t, spec.items[1].MultiSelect && !spec.items[1].NoCustom && slices.Equal(spec.items[1].Default, []string{"a"}), spec.items[1])
	require.That(t, spec.items[2].NoCustom && slices.Equal(spec.items[2].Default, []string{"false"}), spec.items[2])
	require.That(t, spec.items[3].Optional && !spec.items[3].NoCustom, spec.items[3])

	content := spec.encodeContent([][]string{{"z2"}, {"a", "custom"}, {"false"}, nil})
	require.That(t, content["zeta"] == "z2" && content["flag"] == false, content)
	require.That(t, slices.Equal(content["alpha"].([]string), []string{"a", "custom"}), content)
	_, hasNote := content["note"]
	require.That(t, !hasNote, "skipped optional field should be omitted")
}

func TestParseElicitationRejectsUnsupportedSchemas(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"url mode", `{"sessionId":"s1","mode":"url","url":"https://example.invalid","message":"auth"}`},
		{"missing mode", `{"sessionId":"s1","message":"hi","requestedSchema":{"type":"object","properties":{"a":{"type":"string"}}}}`},
		{"password format", `{"sessionId":"s1","mode":"form","message":"pw","requestedSchema":{"type":"object","properties":{"p":{"type":"string","format":"password"}}}}`},
		{"number type", `{"sessionId":"s1","mode":"form","message":"n","requestedSchema":{"type":"object","properties":{"n":{"type":"number"}}}}`},
		{"nested object", `{"sessionId":"s1","mode":"form","message":"o","requestedSchema":{"type":"object","properties":{"o":{"type":"object","properties":{"x":{"type":"string"}}}}}}`},
		{"regex pattern", `{"sessionId":"s1","mode":"form","message":"s","requestedSchema":{"type":"object","properties":{"s":{"type":"string","pattern":"^[a-z]+$"}}}}`},
		{"empty properties", `{"sessionId":"s1","mode":"form","message":"e","requestedSchema":{"type":"object","properties":{}}}`},
		{"duplicate keys", `{"sessionId":"s1","mode":"form","message":"d","requestedSchema":{"type":"object","properties":{"a":{"type":"string"},"a":{"type":"string"}}}}`},
		{"unknown required", `{"sessionId":"s1","mode":"form","message":"r","requestedSchema":{"type":"object","properties":{"a":{"type":"string"}},"required":["missing"]}}`},
		{"duplicate enum const", `{"sessionId":"s1","mode":"form","message":"c","requestedSchema":{"type":"object","properties":{"a":{"type":"string","enum":["x","x"]}}}}`},
		{"mismatched enumNames", `{"sessionId":"s1","mode":"form","message":"m","requestedSchema":{"type":"object","properties":{"a":{"type":"string","enum":["x","y"],"enumNames":["X"]}}}}`},
		{"bidi in message", `{"sessionId":"s1","mode":"form","message":"bad\u202etext","requestedSchema":{"type":"object","properties":{"a":{"type":"string"}}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if spec, err := parseElicitation(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("expected rejection for %s, got %+v", tc.name, spec)
			}
		})
	}
}
