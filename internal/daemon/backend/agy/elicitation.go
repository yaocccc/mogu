package agy

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/backend/questionnaire"
	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	maxElicitationBytes      = 64 << 10
	maxElicitationFields     = 16
	maxElicitationOptions    = 16
	maxElicitationAnswerSize = 8192
)

var errUnsupportedElicitation = errors.New("unsupported elicitation form")

type fieldKind uint8

const (
	fieldString fieldKind = iota
	fieldStringArray
	fieldBool
)

type elicitationField struct {
	key      string
	kind     fieldKind
	required bool
	noCustom bool
	allowed  []string
	minLen   *int
	maxLen   *int
	minItems *int
	maxItems *int
}

type elicitationSpec struct {
	sessionID  string
	toolCallID string
	fields     []elicitationField
	items      []questionnaire.Item
}

type elicitationState struct {
	spec *elicitationSpec
	form *questionnaire.Form
}

type orderedProp struct {
	key string
	raw json.RawMessage
}

func decodeOrderedObject(raw json.RawMessage, limit int) ([]orderedProp, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return nil, errUnsupportedElicitation
	}
	var out []orderedProp
	seen := make(map[string]struct{})
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, ok := ktok.(string)
		if !ok || key == "" {
			return nil, errUnsupportedElicitation
		}
		if _, dup := seen[key]; dup {
			return nil, errUnsupportedElicitation
		}
		seen[key] = struct{}{}
		if len(out) >= limit {
			return nil, errUnsupportedElicitation
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		out = append(out, orderedProp{key: key, raw: val})
	}
	tok, err = dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := tok.(json.Delim); !ok || d != '}' {
		return nil, errUnsupportedElicitation
	}
	if dec.More() {
		return nil, errUnsupportedElicitation
	}
	return out, nil
}

var unsupportedSchemaKeys = []string{
	"properties", "patternProperties", "additionalProperties",
	"allOf", "not", "if", "then", "else", "dependentRequired", "dependentSchemas",
	"$ref", "$dynamicRef", "const", "pattern",
	"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"prefixItems", "contains",
}

func parseElicitation(raw json.RawMessage) (*elicitationSpec, error) {
	if len(raw) == 0 || len(raw) > maxElicitationBytes {
		return nil, errUnsupportedElicitation
	}
	var p struct {
		SessionID       string          `json:"sessionId"`
		ToolCallID      string          `json:"toolCallId"`
		Mode            string          `json:"mode"`
		Message         string          `json:"message"`
		RequestedSchema json.RawMessage `json:"requestedSchema"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return nil, errUnsupportedElicitation
	}
	// Only form mode is advertised; reject URL mode and any omitted/unknown mode with -32602.
	if p.Mode != "form" || strings.TrimSpace(p.SessionID) == "" || len(p.RequestedSchema) == 0 {
		return nil, errUnsupportedElicitation
	}
	topMsg, ok := cleanQuestionText(p.Message, 4096)
	if !ok {
		return nil, errUnsupportedElicitation
	}
	var schema struct {
		Type       string          `json:"type"`
		Properties json.RawMessage `json:"properties"`
		Required   []string        `json:"required"`
	}
	if json.Unmarshal(p.RequestedSchema, &schema) != nil || schema.Type != "object" || len(schema.Properties) == 0 {
		return nil, errUnsupportedElicitation
	}
	props, err := decodeOrderedObject(schema.Properties, maxElicitationFields)
	if err != nil || len(props) == 0 {
		return nil, errUnsupportedElicitation
	}
	propKeys := make(map[string]struct{}, len(props))
	for _, prop := range props {
		propKeys[prop.key] = struct{}{}
	}
	required := make(map[string]bool, len(schema.Required))
	for _, reqKey := range schema.Required {
		if _, exists := propKeys[reqKey]; !exists {
			return nil, errUnsupportedElicitation
		}
		required[reqKey] = true
	}

	spec := &elicitationSpec{
		sessionID:  p.SessionID,
		toolCallID: sanitizeToolID(p.ToolCallID),
		fields:     make([]elicitationField, 0, len(props)),
		items:      make([]questionnaire.Item, 0, len(props)),
	}
	for _, prop := range props {
		f, item, err := parseElicitationField(prop.key, prop.raw, required[prop.key], len(props) == 1, topMsg)
		if err != nil {
			return nil, err
		}
		spec.fields = append(spec.fields, f)
		spec.items = append(spec.items, item)
	}
	return spec, nil
}

type rawChoice struct {
	Const       *string `json:"const"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Type        string  `json:"type"`
}

type rawItems struct {
	Type  string      `json:"type"`
	Enum  []string    `json:"enum"`
	AnyOf []rawChoice `json:"anyOf"`
	OneOf []rawChoice `json:"oneOf"`
}

func parseChoices(choices []rawChoice) (opts []questionnaire.Option, allowed []string, allowCustom bool, err error) {
	seenVal := make(map[string]struct{}, len(choices))
	seenLabel := make(map[string]struct{}, len(choices))
	for _, c := range choices {
		if c.Const == nil {
			if c.Type == "string" && c.Title == "" && c.Description == "" {
				allowCustom = true
				continue
			}
			return nil, nil, false, errUnsupportedElicitation
		}
		if c.Type != "" && c.Type != "string" {
			return nil, nil, false, errUnsupportedElicitation
		}
		val := *c.Const
		if !validOptionText(val, 1024) {
			return nil, nil, false, errUnsupportedElicitation
		}
		if _, dup := seenVal[val]; dup {
			return nil, nil, false, errUnsupportedElicitation
		}
		seenVal[val] = struct{}{}
		title, ok := cleanInlineText(c.Title, 1024)
		if !ok {
			return nil, nil, false, errUnsupportedElicitation
		}
		desc, ok := cleanQuestionText(c.Description, 1024)
		if !ok {
			return nil, nil, false, errUnsupportedElicitation
		}
		disp := questionnaire.AnswerLabel(cmp.Or(title, val))
		if disp == "" {
			return nil, nil, false, errUnsupportedElicitation
		}
		if _, dup := seenLabel[disp]; dup {
			return nil, nil, false, errUnsupportedElicitation
		}
		seenLabel[disp] = struct{}{}
		opts = append(opts, questionnaire.Option{Value: val, Label: title, Description: desc})
		allowed = append(allowed, val)
		if len(opts) > maxElicitationOptions {
			return nil, nil, false, errUnsupportedElicitation
		}
	}
	if len(opts) == 0 {
		return nil, nil, false, errUnsupportedElicitation
	}
	return opts, allowed, allowCustom, nil
}

func parseEnumOptions(enum, enumNames []string) ([]questionnaire.Option, []string, error) {
	if len(enum) == 0 || len(enum) > maxElicitationOptions {
		return nil, nil, errUnsupportedElicitation
	}
	if len(enumNames) != 0 && len(enumNames) != len(enum) {
		return nil, nil, errUnsupportedElicitation
	}
	seenVal := make(map[string]struct{}, len(enum))
	seenLabel := make(map[string]struct{}, len(enum))
	opts := make([]questionnaire.Option, 0, len(enum))
	allowed := make([]string, 0, len(enum))
	for i, val := range enum {
		if !validOptionText(val, 1024) {
			return nil, nil, errUnsupportedElicitation
		}
		if _, dup := seenVal[val]; dup {
			return nil, nil, errUnsupportedElicitation
		}
		seenVal[val] = struct{}{}
		var label string
		if len(enumNames) > 0 {
			var ok bool
			label, ok = cleanInlineText(enumNames[i], 1024)
			if !ok {
				return nil, nil, errUnsupportedElicitation
			}
		}
		disp := questionnaire.AnswerLabel(cmp.Or(label, val))
		if disp == "" {
			return nil, nil, errUnsupportedElicitation
		}
		if _, dup := seenLabel[disp]; dup {
			return nil, nil, errUnsupportedElicitation
		}
		seenLabel[disp] = struct{}{}
		opts = append(opts, questionnaire.Option{Value: val, Label: label})
		allowed = append(allowed, val)
	}
	return opts, allowed, nil
}

func parseElicitationField(key string, raw json.RawMessage, required, single bool, topMsg string) (elicitationField, questionnaire.Item, error) {
	var rawMap map[string]json.RawMessage
	if json.Unmarshal(raw, &rawMap) != nil {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	for _, bad := range unsupportedSchemaKeys {
		if _, exists := rawMap[bad]; exists {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
	}
	var s struct {
		Type        string          `json:"type"`
		Title       string          `json:"title"`
		Description string          `json:"description"`
		Format      string          `json:"format"`
		Enum        []string        `json:"enum"`
		EnumNames   []string        `json:"enumNames"`
		OneOf       []rawChoice     `json:"oneOf"`
		AnyOf       []rawChoice     `json:"anyOf"`
		Items       *rawItems       `json:"items"`
		MinLength   *int            `json:"minLength"`
		MaxLength   *int            `json:"maxLength"`
		MinItems    *int            `json:"minItems"`
		MaxItems    *int            `json:"maxItems"`
		Default     json.RawMessage `json:"default"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	if strings.EqualFold(strings.TrimSpace(s.Format), "password") {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	title, ok := cleanInlineText(s.Title, 1024)
	if !ok {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	desc, ok := cleanQuestionText(s.Description, 4096)
	if !ok {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	cleanKey, ok := cleanInlineText(key, 128)
	if !ok {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}

	var questionText, tabLabel string
	if single {
		tabLabel = truncateBytes(title, 128)
		switch {
		case desc != "" && topMsg != "" && topMsg != desc && !strings.Contains(desc, topMsg) && len(topMsg)+1+len(desc) <= 4096:
			questionText = topMsg + "\n" + desc
		case desc != "":
			questionText = desc
		case topMsg != "":
			questionText = topMsg
		case title != "":
			questionText = title
		default:
			questionText = cleanKey
		}
	} else {
		tabLabel = cmp.Or(truncateBytes(title, 128), cleanKey)
		switch {
		case title != "" && desc != "" && title != desc && len(title)+1+len(desc) <= 4096:
			questionText = title + "\n" + desc
		case desc != "":
			questionText = desc
		case title != "":
			questionText = title
		default:
			questionText = cleanKey
		}
	}
	if strings.TrimSpace(questionText) == "" {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}

	f := elicitationField{key: key, required: required}
	item := questionnaire.Item{
		Text:     questionText,
		Label:    tabLabel,
		Optional: !required,
	}

	switch s.Type {
	case "string", "":
		if s.Type == "" && len(s.OneOf) == 0 && len(s.AnyOf) == 0 {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if s.Items != nil || s.MinItems != nil || s.MaxItems != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if len(s.Enum) > 0 && (len(s.OneOf) > 0 || len(s.AnyOf) > 0) || len(s.OneOf) > 0 && len(s.AnyOf) > 0 {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		f.kind = fieldString
		switch {
		case len(s.Enum) > 0:
			opts, allowed, err := parseEnumOptions(s.Enum, s.EnumNames)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, true
			f.noCustom, f.allowed = true, allowed
		case len(s.OneOf) > 0 || len(s.AnyOf) > 0:
			choices := s.OneOf
			if len(choices) == 0 {
				choices = s.AnyOf
			}
			opts, allowed, allowCustom, err := parseChoices(choices)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, !allowCustom
			f.noCustom, f.allowed = !allowCustom, allowed
		default:
			if s.MinLength != nil && *s.MinLength < 0 || s.MaxLength != nil && (*s.MaxLength <= 0 || *s.MaxLength > maxElicitationAnswerSize) {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			if s.MinLength != nil && s.MaxLength != nil && *s.MinLength > *s.MaxLength {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			f.minLen, f.maxLen = s.MinLength, s.MaxLength
		}
		if len(s.Default) > 0 && string(bytes.TrimSpace(s.Default)) != "null" {
			var def string
			if json.Unmarshal(s.Default, &def) != nil {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			if f.noCustom {
				if slices.Contains(f.allowed, def) {
					item.Default = []string{def}
				}
			} else if strings.TrimSpace(questionnaire.CleanAnswer(def)) != "" {
				item.Default = []string{def}
			}
		}

	case "array":
		if s.Items == nil || len(s.Enum) > 0 || len(s.OneOf) > 0 || len(s.AnyOf) > 0 || s.MinLength != nil || s.MaxLength != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if s.MinItems != nil && *s.MinItems < 0 || s.MaxItems != nil && (*s.MaxItems <= 0 || *s.MaxItems > 64) {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if s.MinItems != nil && s.MaxItems != nil && *s.MinItems > *s.MaxItems {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		f.kind = fieldStringArray
		f.minItems, f.maxItems = s.MinItems, s.MaxItems
		item.MultiSelect = true
		it := s.Items
		if len(it.Enum) > 0 && (len(it.AnyOf) > 0 || len(it.OneOf) > 0) || len(it.AnyOf) > 0 && len(it.OneOf) > 0 {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		switch {
		case len(it.Enum) > 0:
			if it.Type != "" && it.Type != "string" {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			opts, allowed, err := parseEnumOptions(it.Enum, nil)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, true
			f.noCustom, f.allowed = true, allowed
		case len(it.AnyOf) > 0 || len(it.OneOf) > 0:
			if it.Type != "" && it.Type != "string" {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			choices := it.AnyOf
			if len(choices) == 0 {
				choices = it.OneOf
			}
			opts, allowed, allowCustom, err := parseChoices(choices)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, !allowCustom
			f.noCustom, f.allowed = !allowCustom, allowed
		case it.Type == "string":
			item.NoCustom = false
		default:
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if len(s.Default) > 0 && string(bytes.TrimSpace(s.Default)) != "null" {
			var defs []string
			if json.Unmarshal(s.Default, &defs) != nil {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			for _, d := range defs {
				if f.noCustom {
					if slices.Contains(f.allowed, d) {
						item.Default = append(item.Default, d)
					}
				} else if strings.TrimSpace(questionnaire.CleanAnswer(d)) != "" {
					item.Default = append(item.Default, d)
				}
			}
		}

	case "boolean":
		if len(s.Enum) > 0 || len(s.OneOf) > 0 || len(s.AnyOf) > 0 || s.Items != nil || s.MinLength != nil || s.MaxLength != nil || s.MinItems != nil || s.MaxItems != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		f.kind = fieldBool
		f.noCustom = true
		f.allowed = []string{"true", "false"}
		item.NoCustom = true
		item.Options = []questionnaire.Option{
			{Value: "true", Label: "Yes"},
			{Value: "false", Label: "No"},
		}
		if len(s.Default) > 0 && string(bytes.TrimSpace(s.Default)) != "null" {
			var def bool
			if json.Unmarshal(s.Default, &def) != nil {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			if def {
				item.Default = []string{"true"}
			} else {
				item.Default = []string{"false"}
			}
		}

	default:
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}

	return f, item, nil
}

func (e *elicitationSpec) newForm() *questionnaire.Form {
	return questionnaire.NewForm(e.items, e.validateAnswers)
}

func (e *elicitationSpec) validateAnswers(answers [][]string) error {
	if len(answers) != len(e.fields) {
		return fmt.Errorf("expected %d answers", len(e.fields))
	}
	for i, f := range e.fields {
		vals := answers[i]
		if len(vals) == 0 {
			if f.required {
				return fmt.Errorf("question %d is required", i+1)
			}
			continue
		}
		switch f.kind {
		case fieldString:
			if len(vals) != 1 {
				return fmt.Errorf("question %d accepts a single value", i+1)
			}
			v := vals[0]
			if len(v) > maxElicitationAnswerSize {
				return fmt.Errorf("answer exceeds %d bytes", maxElicitationAnswerSize)
			}
			if f.noCustom && !slices.Contains(f.allowed, v) {
				return fmt.Errorf("invalid choice for question %d", i+1)
			}
			rc := utf8.RuneCountInString(v)
			if f.minLen != nil && rc < *f.minLen {
				return fmt.Errorf("answer must be at least %d characters", *f.minLen)
			}
			if f.maxLen != nil && rc > *f.maxLen {
				return fmt.Errorf("answer must be at most %d characters", *f.maxLen)
			}
		case fieldStringArray:
			if f.minItems != nil && len(vals) < *f.minItems {
				return fmt.Errorf("choose at least %d items", *f.minItems)
			}
			if f.maxItems != nil && len(vals) > *f.maxItems {
				return fmt.Errorf("choose at most %d items", *f.maxItems)
			}
			for _, v := range vals {
				if len(v) > maxElicitationAnswerSize {
					return fmt.Errorf("answer exceeds %d bytes", maxElicitationAnswerSize)
				}
				if f.noCustom && !slices.Contains(f.allowed, v) {
					return fmt.Errorf("invalid choice for question %d", i+1)
				}
			}
		case fieldBool:
			if len(vals) != 1 || vals[0] != "true" && vals[0] != "false" {
				return fmt.Errorf("invalid boolean choice for question %d", i+1)
			}
		}
	}
	data, err := json.Marshal(e.encodeContent(answers))
	if err != nil || len(data) > maxElicitationBytes {
		return fmt.Errorf("answers exceed %d bytes", maxElicitationBytes)
	}
	return nil
}

func (e *elicitationSpec) encodeContent(answers [][]string) map[string]any {
	content := make(map[string]any, len(e.fields))
	for i, f := range e.fields {
		vals := answers[i]
		if len(vals) == 0 {
			continue
		}
		switch f.kind {
		case fieldString:
			content[f.key] = vals[0]
		case fieldStringArray:
			content[f.key] = slices.Clone(vals)
		case fieldBool:
			content[f.key] = vals[0] == "true"
		}
	}
	return content
}

func cleanQuestionText(s string, maxBytes int) (string, bool) {
	if s == "" {
		return "", true
	}
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return "", false
	}
	for _, r := range s {
		if r != '\n' && r != '\r' && r != '\t' && (unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069') {
			return "", false
		}
	}
	return strings.TrimSpace(questionnaire.QuestionText(s)), true
}

func cleanInlineText(s string, maxBytes int) (string, bool) {
	if s == "" {
		return "", true
	}
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return "", false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return "", false
		}
	}
	return strings.TrimSpace(questionnaire.QuestionText(s)), true
}

func validOptionText(s string, maxBytes int) bool {
	if strings.TrimSpace(s) == "" || len(s) > maxBytes || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return false
		}
	}
	return true
}

func truncateBytes(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	n := limit
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return strings.TrimSpace(s[:n])
}

func (b *binding) handleElicitationRequest(frameSeq uint64, raw json.RawMessage, req *rpcRequest) {
	reject := func(code int) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = req.Reject(ctx, code)
	}
	cancelNow := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = req.CancelElicitation(ctx)
	}

	spec, err := parseElicitation(raw)
	if err != nil {
		reject(-32602)
		return
	}
	if spec.sessionID != b.sessionID {
		cancelNow()
		return
	}

	form := spec.newForm()

	b.mu.Lock()
	op, promptID := b.proj.op, b.promptID
	if !b.promptActiveLocked(op, promptID) || frameSeq <= b.promptSeq || len(b.dialogs) >= maxLiveDialogs {
		b.mu.Unlock()
		cancelNow()
		return
	}
	b.proj.emitted = true
	b.nextDialog++
	token := fmt.Sprintf("agy-elicit-%d", b.nextDialog)
	itemID := cmp.Or(spec.toolCallID, token)
	b.dialogs[token] = &pendingDialog{
		token:    token,
		op:       op,
		promptID: promptID,
		itemID:   itemID,
		req:      req,
		elicitation: &elicitationState{
			spec: spec,
			form: form,
		},
	}
	ev := form.Prompt(token, "", itemID, op, 0, false)
	b.mu.Unlock()

	b.emit(ev)
}

func (b *binding) answerElicitation(ctx context.Context, a driver.Answer, p *pendingDialog) error {
	b.mu.Lock()
	if b.closed || b.c.Err() != nil {
		b.mu.Unlock()
		return driver.ErrClosed
	}
	if b.dialogs[a.ID] != p || p.op != a.OperationID || p.itemID != a.ItemID {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	if !a.Cancelled && !b.promptActiveLocked(p.op, p.promptID) {
		b.mu.Unlock()
		return driver.ErrNotFound
	}
	if err := p.elicitation.form.Validate(&a); err != nil {
		b.mu.Unlock()
		return err
	}
	step, answers := p.elicitation.form.Advance(&a)
	switch step {
	case questionnaire.StepContinue, questionnaire.StepFreeText:
		oldID := p.token
		b.nextDialog++
		nextToken := fmt.Sprintf("agy-elicit-%d", b.nextDialog)
		delete(b.dialogs, oldID)
		p.token = nextToken
		b.dialogs[nextToken] = p
		nextEv := p.elicitation.form.Prompt(nextToken, "", p.itemID, p.op, 0, step == questionnaire.StepFreeText)
		b.mu.Unlock()

		b.emit(driver.Event{
			Kind:        driver.ApprovalEnded,
			OperationID: p.op,
			ItemID:      p.itemID,
			Dialog:      &driver.Dialog{ID: oldID},
		})
		b.emit(nextEv)
		return nil
	}
	spec := p.elicitation.spec
	b.mu.Unlock()

	var reply map[string]any
	if step == questionnaire.StepCancel {
		reply = map[string]any{"action": "decline"}
	} else {
		reply = map[string]any{
			"action":  "accept",
			"content": spec.encodeContent(answers),
		}
	}

	consume := func() error {
		if !a.Cancelled && b.d != nil {
			if err := b.d.store.Scope().Check(b.src.Key); err != nil {
				return err
			}
		}
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.closed || b.c.Err() != nil {
			return driver.ErrClosed
		}
		if !a.Cancelled && !b.promptActiveLocked(p.op, p.promptID) {
			return driver.ErrNotFound
		}
		if b.dialogs[a.ID] != p {
			return driver.ErrNotFound
		}
		delete(b.dialogs, a.ID)
		return nil
	}

	st, err := p.req.ReplyChecked(ctx, reply, consume)
	if err != nil {
		if st == writeNone {
			switch {
			case errors.Is(err, driver.ErrNotFound):
				return driver.ErrNotFound
			case errors.Is(err, driver.ErrClosed) || b.isClosed():
				return driver.ErrClosed
			default:
				return driver.ErrAnswerNotWritten
			}
		}
		return errors.Join(driver.ErrDeliveryUnknown, err)
	}
	b.emit(driver.Event{
		Kind:        driver.ApprovalEnded,
		OperationID: p.op,
		ItemID:      p.itemID,
		Dialog:      &driver.Dialog{ID: a.ID},
	})
	return nil
}
