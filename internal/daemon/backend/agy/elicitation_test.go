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
	require.That(t, spec.sessionID == "s1" && spec.toolCallID == "tc1" && spec.message == "Configure project" && len(spec.fields) == 4, spec)
	f := spec.newForm()
	ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
	require.That(t, ev.Dialog.Questionnaire != nil && ev.Dialog.Questionnaire.Message == "Configure project", ev.Dialog.Questionnaire)
	require.That(t, spec.items[0].Text == "Zeta", spec.items[0])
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
		{"items password format", `{"sessionId":"s1","mode":"form","message":"pw","requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","format":"password"}}}}}`},
		{"anyOf password format", `{"sessionId":"s1","mode":"form","message":"pw","requestedSchema":{"type":"object","properties":{"x":{"anyOf":[{"const":"a"},{"type":"string","format":"password"}]}}}}`},
		{"items anyOf password format", `{"sessionId":"s1","mode":"form","message":"pw","requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"anyOf":[{"const":"a"},{"type":"string","format":"password"}]}}}}}`},
		{"minItems exceeds protocol 64", `{"sessionId":"s1","mode":"form","message":"many","requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string"},"minItems":65}}}}`},
		{"strict array minItems exceeds choices", `{"sessionId":"s1","mode":"form","message":"few","requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","enum":["a","b"]},"minItems":3}}}}`},
		{"required strict enum unsatisfiable minLength", `{"sessionId":"s1","mode":"form","message":"len","requestedSchema":{"type":"object","properties":{"x":{"type":"string","enum":["a","bb"],"minLength":3}},"required":["x"]}}`},
		{"items unsupported pattern", `{"sessionId":"s1","mode":"form","message":"pat","requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","pattern":"^[a-z]+$"}}}}}`},
		{"anyOf unsupported pattern", `{"sessionId":"s1","mode":"form","message":"pat","requestedSchema":{"type":"object","properties":{"x":{"anyOf":[{"const":"a"},{"type":"string","pattern":"^[a-z]+$"}]}}}}`},
		{"conflicting parent and anyOf custom length", `{"sessionId":"s1","mode":"form","message":"conflict","requestedSchema":{"type":"object","properties":{"x":{"type":"string","minLength":5,"anyOf":[{"const":"a"},{"type":"string","maxLength":3}]}},"required":["x"]}}`},
		{"root additionalProperties true", `{"sessionId":"s1","mode":"form","message":"ap","requestedSchema":{"type":"object","additionalProperties":true,"properties":{"a":{"type":"string"}}}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if spec, err := parseElicitation(json.RawMessage(tc.raw)); err == nil {
				t.Fatalf("expected rejection for %s, got %+v", tc.name, spec)
			}
		})
	}
}

func TestValidateElicitationEnforcesNestedAndEnumLengthConstraints(t *testing.T) {
	t.Run("items maxLength and minLength", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Tags",
			"requestedSchema":{"type":"object","properties":{"tags":{"type":"array","items":{"type":"string","minLength":2,"maxLength":3}}},"required":["tags"]}
		}`))
		require.NoError(t, err)
		require.That(t, spec.validateAnswers([][]string{{"abcd"}}) != nil, "accepted item exceeding items.maxLength")
		require.That(t, spec.validateAnswers([][]string{{"a"}}) != nil, "accepted item shorter than items.minLength")
		require.NoError(t, spec.validateAnswers([][]string{{"ab", "xyz"}}))
	})

	t.Run("anyOf custom branch maxLength", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Pick",
			"requestedSchema":{"type":"object","properties":{"x":{"anyOf":[{"const":"long-preset","title":"Preset"},{"type":"string","minLength":2,"maxLength":3}]}},"required":["x"]}
		}`))
		require.NoError(t, err)
		require.NoError(t, spec.validateAnswers([][]string{{"long-preset"}}))
		require.That(t, spec.validateAnswers([][]string{{"toolong"}}) != nil, "accepted custom value exceeding anyOf maxLength")
		require.That(t, spec.validateAnswers([][]string{{"a"}}) != nil, "accepted custom value below anyOf minLength")
		require.NoError(t, spec.validateAnswers([][]string{{"abc"}}))
	})

	t.Run("string enum enforces minLength", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Pick",
			"requestedSchema":{"type":"object","properties":{"x":{"type":"string","enum":["a","abcd"],"minLength":3}},"required":["x"]}
		}`))
		require.NoError(t, err)
		require.That(t, spec.validateAnswers([][]string{{"a"}}) != nil, "accepted enum option below minLength")
		require.NoError(t, spec.validateAnswers([][]string{{"abcd"}}))
	})
}
