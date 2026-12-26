package agy

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
	"github.com/yaocccc/mogu/internal/view"
)

func TestParseElicitationPreservesOrderAndTypes(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

func TestParseElicitationFiltersUnsatisfiableOptions(t *testing.T) {
	t.Parallel()
	t.Run("string enum filters unsatisfiable options", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Deploy target",
			"requestedSchema":{"type":"object","properties":{
				"env":{"type":"string","title":"Env","enum":["x","prod"],"enumNames":["Local","Production"],"minLength":3}
			},"required":["env"]}
		}`))
		require.NoError(t, err)
		require.That(t, spec.items[0].NoCustom, "strict enum must remain noCustom")
		require.That(t, len(spec.items[0].Options) == 1 && spec.items[0].Options[0].Value == "prod" && spec.items[0].Options[0].Label == "Production", spec.items[0].Options)

		f := spec.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		require.That(t, slices.Equal(ev.Dialog.Questionnaire.Questions[0].Options, []string{"Production"}), ev.Dialog.Questionnaire.Questions[0].Options)

		reply := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"Production"}}}
		require.NoError(t, f.Validate(&reply))
		step, answers := f.Advance(&reply)
		require.That(t, step == questionnaire.StepSubmit, step)
		require.That(t, spec.encodeContent(answers)["env"] == "prod", spec.encodeContent(answers))
	})

	t.Run("string enum drops filtered default and keeps satisfiable default", func(t *testing.T) {
		specDropped, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Deploy target",
			"requestedSchema":{"type":"object","properties":{
				"env":{"type":"string","enum":["x","prod"],"enumNames":["Local","Production"],"minLength":3,"default":"x"}
			},"required":["env"]}
		}`))
		require.NoError(t, err)
		require.That(t, len(specDropped.items[0].Default) == 0, specDropped.items[0].Default)

		specKept, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Deploy target",
			"requestedSchema":{"type":"object","properties":{
				"env":{"type":"string","enum":["x","prod"],"enumNames":["Local","Production"],"minLength":3,"default":"prod"}
			},"required":["env"]}
		}`))
		require.NoError(t, err)
		f := specKept.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		ans := ev.Dialog.Questionnaire.Questions[0].Answer
		require.That(t, ans != nil && slices.Equal(ans.Choices, []string{"Production"}), ans)
		require.That(t, driver.ValidQuestionReply(ev.Dialog.Questionnaire, nil, ans), ans)
	})

	t.Run("array items enum filters unsatisfiable options and preserves order", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Targets",
			"requestedSchema":{"type":"object","properties":{
				"envs":{"type":"array","items":{"type":"string","enum":["x","prod","stage"],"enumNames":["Local","Prod","Stage"],"minLength":3},"minItems":2}
			},"required":["envs"]}
		}`))
		require.NoError(t, err)
		require.That(t, spec.items[0].NoCustom, "strict array enum must remain noCustom")
		require.That(t, len(spec.items[0].Options) == 2 && spec.items[0].Options[0].Value == "prod" && spec.items[0].Options[1].Value == "stage", spec.items[0].Options)

		f := spec.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		require.That(t, slices.Equal(ev.Dialog.Questionnaire.Questions[0].Options, []string{"Prod", "Stage"}), ev.Dialog.Questionnaire.Questions[0].Options)

		reply := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"Prod", "Stage"}}}
		require.NoError(t, f.Validate(&reply))
		step, answers := f.Advance(&reply)
		require.That(t, step == questionnaire.StepSubmit, step)
		require.That(t, slices.Equal(spec.encodeContent(answers)["envs"].([]string), []string{"prod", "stage"}), spec.encodeContent(answers))
	})

	t.Run("rejects strict enum when filtered options cannot satisfy schema", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{"array filtered options below minItems", `{"sessionId":"s1","mode":"form","message":"Targets","requestedSchema":{"type":"object","properties":{"envs":{"type":"array","items":{"type":"string","enum":["x","prod","stage"],"enumNames":["Local","Prod","Stage"],"minLength":3},"minItems":3}}}}`},
			{"optional strict string enum all filtered", `{"sessionId":"s1","mode":"form","message":"Env","requestedSchema":{"type":"object","properties":{"env":{"type":"string","enum":["x","yy"],"enumNames":["X","YY"],"minLength":3}}}}`},
			{"optional strict array enum all filtered", `{"sessionId":"s1","mode":"form","message":"Envs","requestedSchema":{"type":"object","properties":{"envs":{"type":"array","items":{"type":"string","enum":["x","yy"],"minLength":3}}}}}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if spec, err := parseElicitation(json.RawMessage(tc.raw)); err == nil {
					t.Fatalf("expected rejection for %s, got %+v", tc.name, spec)
				}
			})
		}
	})

	t.Run("anyOf keeps satisfiable option description and custom path", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Env",
			"requestedSchema":{"type":"object","properties":{
				"env":{"type":"string","minLength":3,"anyOf":[
					{"const":"x","title":"Local","description":"Short value"},
					{"const":"prod","title":"Production","description":"Live target"},
					{"type":"string","minLength":3}
				]}
			},"required":["env"]}
		}`))
		require.NoError(t, err)
		require.That(t, !spec.items[0].NoCustom && len(spec.items[0].Options) == 1, spec.items[0])
		require.That(t, spec.items[0].Options[0].Value == "prod" && spec.items[0].Options[0].Label == "Production" && spec.items[0].Options[0].Description == "Live target", spec.items[0].Options[0])

		f := spec.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		require.That(t, slices.Equal(ev.Dialog.Questionnaire.Questions[0].Options, []string{"Production"}), ev.Dialog.Questionnaire.Questions[0].Options)
		require.That(t, slices.Equal(ev.Dialog.Questionnaire.Questions[0].OptionDescriptions, []string{"Live target"}), ev.Dialog.Questionnaire.Questions[0].OptionDescriptions)

		reply := driver.Answer{Answer: &view.QuestionAnswer{Custom: []string{"staging"}}}
		require.NoError(t, f.Validate(&reply))
		step, answers := f.Advance(&reply)
		require.That(t, step == questionnaire.StepSubmit, step)
		require.That(t, spec.encodeContent(answers)["env"] == "staging", spec.encodeContent(answers))
	})
}

func TestParseElicitationDistinguishesOneOfAndAnyOf(t *testing.T) {
	t.Parallel()
	t.Run("rejects ambiguous oneOf with string branch", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{"string oneOf with minLength string branch", `{"sessionId":"s1","mode":"form","message":"Env","requestedSchema":{"type":"object","properties":{"env":{"type":"string","oneOf":[{"const":"local","title":"Local"},{"type":"string","minLength":3}]}},"required":["env"]}}`},
			{"string oneOf with unbounded string branch", `{"sessionId":"s1","mode":"form","message":"Env","requestedSchema":{"type":"object","properties":{"env":{"type":"string","oneOf":[{"const":"local","title":"Local"},{"type":"string"}]}},"required":["env"]}}`},
			{"array items oneOf with string branch", `{"sessionId":"s1","mode":"form","message":"Envs","requestedSchema":{"type":"object","properties":{"envs":{"type":"array","items":{"type":"string","oneOf":[{"const":"local","title":"Local"},{"type":"string","minLength":3}]}}},"required":["envs"]}}`},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if spec, err := parseElicitation(json.RawMessage(tc.raw)); err == nil {
					t.Fatalf("expected rejection for %s, got %+v", tc.name, spec)
				}
			})
		}
	})

	t.Run("accepts mutually exclusive const oneOf on string and array", func(t *testing.T) {
		specStr, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Engine",
			"requestedSchema":{"type":"object","properties":{
				"engine":{"type":"string","oneOf":[{"const":"pg","title":"PostgreSQL"},{"const":"sqlite","title":"SQLite"}]}
			},"required":["engine"]}
		}`))
		require.NoError(t, err)
		require.That(t, specStr.items[0].NoCustom && len(specStr.items[0].Options) == 2, specStr.items[0])
		fStr := specStr.newForm()
		_ = fStr.Prompt("q1", "", "tc1", "op1", 0, false)
		replyStr := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL"}}}
		require.NoError(t, fStr.Validate(&replyStr))
		step, answers := fStr.Advance(&replyStr)
		require.That(t, step == questionnaire.StepSubmit && specStr.encodeContent(answers)["engine"] == "pg", answers)

		specArr, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Engines",
			"requestedSchema":{"type":"object","properties":{
				"engines":{"type":"array","items":{"type":"string","oneOf":[{"const":"pg","title":"PostgreSQL"},{"const":"sqlite","title":"SQLite"}]}}
			},"required":["engines"]}
		}`))
		require.NoError(t, err)
		require.That(t, specArr.items[0].NoCustom && len(specArr.items[0].Options) == 2, specArr.items[0])
		fArr := specArr.newForm()
		_ = fArr.Prompt("q1", "", "tc1", "op1", 0, false)
		replyArr := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"PostgreSQL", "SQLite"}}}
		require.NoError(t, fArr.Validate(&replyArr))
		step, answers = fArr.Advance(&replyArr)
		require.That(t, step == questionnaire.StepSubmit && slices.Equal(specArr.encodeContent(answers)["engines"].([]string), []string{"pg", "sqlite"}), answers)
	})

	t.Run("accepts valid anyOf with preset and free-text on string and array", func(t *testing.T) {
		specStr, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Env",
			"requestedSchema":{"type":"object","properties":{
				"env":{"type":"string","anyOf":[{"const":"local","title":"Local"},{"type":"string","minLength":3}]}
			},"required":["env"]}
		}`))
		require.NoError(t, err)
		require.That(t, !specStr.items[0].NoCustom, specStr.items[0])

		fPreset := specStr.newForm()
		_ = fPreset.Prompt("q1", "", "tc1", "op1", 0, false)
		replyPreset := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"Local"}}}
		require.NoError(t, fPreset.Validate(&replyPreset))
		step, answers := fPreset.Advance(&replyPreset)
		require.That(t, step == questionnaire.StepSubmit && specStr.encodeContent(answers)["env"] == "local", answers)

		fCustom := specStr.newForm()
		_ = fCustom.Prompt("q1", "", "tc1", "op1", 0, false)
		replyShort := driver.Answer{Answer: &view.QuestionAnswer{Custom: []string{"ab"}}}
		require.NoError(t, fCustom.Validate(&replyShort))
		step, _ = fCustom.Advance(&replyShort)
		require.That(t, step == questionnaire.StepContinue, "short custom input should re-prompt")
		_ = fCustom.Prompt("q2", "", "tc1", "op1", 0, false)
		replyLong := driver.Answer{Answer: &view.QuestionAnswer{Custom: []string{"staging"}}}
		require.NoError(t, fCustom.Validate(&replyLong))
		step, answers = fCustom.Advance(&replyLong)
		require.That(t, step == questionnaire.StepSubmit && specStr.encodeContent(answers)["env"] == "staging", answers)

		specArr, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Envs",
			"requestedSchema":{"type":"object","properties":{
				"envs":{"type":"array","items":{"type":"string","anyOf":[{"const":"local","title":"Local"},{"type":"string","minLength":3}]}}
			},"required":["envs"]}
		}`))
		require.NoError(t, err)
		fArr := specArr.newForm()
		_ = fArr.Prompt("q1", "", "tc1", "op1", 0, false)
		replyArr := driver.Answer{Answer: &view.QuestionAnswer{Choices: []string{"Local"}, Custom: []string{"staging"}}}
		require.NoError(t, fArr.Validate(&replyArr))
		step, answers = fArr.Advance(&replyArr)
		require.That(t, step == questionnaire.StepSubmit && slices.Equal(specArr.encodeContent(answers)["envs"].([]string), []string{"local", "staging"}), answers)
	})
}

func TestParseElicitationArrayDefaultDisplayCollision(t *testing.T) {
	t.Parallel()
	t.Run("disambiguates preset label colliding with custom default and preserves wire values", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Databases",
			"requestedSchema":{"type":"object","properties":{
				"db":{
					"type":"array",
					"items":{"anyOf":[{"const":"pg","title":"PostgreSQL"},{"type":"string"}]},
					"default":["pg","PostgreSQL"]
				}
			},"required":["db"]}
		}`))
		require.NoError(t, err)
		f := spec.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		q := ev.Dialog.Questionnaire
		ans := q.Questions[0].Answer
		require.That(t, ans != nil, "expected default answer")
		require.That(t, driver.ValidQuestionReply(q, nil, ans), "default answer must pass ValidQuestionReply:", ans, q.Questions[0].Options)
		require.That(t, slices.Equal(q.Questions[0].Options, []string{"PostgreSQL (pg)"}), q.Questions[0].Options)

		reply := driver.Answer{Answer: ans}
		require.NoError(t, f.Validate(&reply))
		step, answers := f.Advance(&reply)
		require.That(t, step == questionnaire.StepSubmit, step)
		require.That(t, slices.Equal(spec.encodeContent(answers)["db"].([]string), []string{"pg", "PostgreSQL"}), spec.encodeContent(answers))
	})

	t.Run("rejects unresolvable default label collision without dropping values", func(t *testing.T) {
		cases := []struct {
			name string
			raw  string
		}{
			{
				"disambiguated label also in custom defaults",
				`{"sessionId":"s1","mode":"form","message":"DB","requestedSchema":{"type":"object","properties":{"db":{"type":"array","items":{"anyOf":[{"const":"pg","title":"PostgreSQL"},{"type":"string"}]},"default":["pg","PostgreSQL","PostgreSQL (pg)"]}}}}`,
			},
			{
				"disambiguated label collides with sibling option",
				`{"sessionId":"s1","mode":"form","message":"DB","requestedSchema":{"type":"object","properties":{"db":{"type":"array","items":{"anyOf":[{"const":"pg","title":"PostgreSQL"},{"const":"other","title":"PostgreSQL (pg)"},{"type":"string"}]},"default":["pg","PostgreSQL"]}}}}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if spec, err := parseElicitation(json.RawMessage(tc.raw)); err == nil {
					t.Fatalf("expected rejection for %s, got %+v", tc.name, spec)
				}
			})
		}
	})

	t.Run("normal non-colliding array default keeps original labels and wire values", func(t *testing.T) {
		spec, err := parseElicitation(json.RawMessage(`{
			"sessionId":"s1","mode":"form","message":"Databases",
			"requestedSchema":{"type":"object","properties":{
				"db":{
					"type":"array",
					"items":{"anyOf":[{"const":"pg","title":"PostgreSQL"},{"const":"sqlite","title":"SQLite"},{"type":"string"}]},
					"default":["pg","custom-db"]
				}
			},"required":["db"]}
		}`))
		require.NoError(t, err)
		f := spec.newForm()
		ev := f.Prompt("q1", "", "tc1", "op1", 0, false)
		q := ev.Dialog.Questionnaire
		ans := q.Questions[0].Answer
		require.That(t, slices.Equal(q.Questions[0].Options, []string{"PostgreSQL", "SQLite"}), q.Questions[0].Options)
		require.That(t, ans != nil && driver.ValidQuestionReply(q, nil, ans), ans)

		reply := driver.Answer{Answer: ans}
		require.NoError(t, f.Validate(&reply))
		step, answers := f.Advance(&reply)
		require.That(t, step == questionnaire.StepSubmit, step)
		require.That(t, slices.Equal(spec.encodeContent(answers)["db"].([]string), []string{"pg", "custom-db"}), spec.encodeContent(answers))
	})
}
