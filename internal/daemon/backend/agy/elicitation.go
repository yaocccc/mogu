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
	key          string
	kind         fieldKind
	required     bool
	noCustom     bool
	allowed      []string
	minLen       *int
	maxLen       *int
	customMinLen *int
	customMaxLen *int
	minItems     *int
	maxItems     *int
}

type elicitationSpec struct {
	sessionID  string
	toolCallID string
	message    string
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

var (
	allowedRootSchemaKeys = map[string]struct{}{
		"$schema": {}, "type": {}, "title": {}, "description": {},
		"properties": {}, "required": {}, "additionalProperties": {},
	}
	allowedFieldSchemaKeys = map[string]struct{}{
		"type": {}, "title": {}, "description": {}, "format": {},
		"enum": {}, "enumNames": {}, "oneOf": {}, "anyOf": {},
		"items": {}, "minLength": {}, "maxLength": {},
		"minItems": {}, "maxItems": {}, "uniqueItems": {}, "default": {},
	}
	allowedItemsSchemaKeys = map[string]struct{}{
		"type": {}, "title": {}, "description": {}, "format": {},
		"enum": {}, "enumNames": {}, "oneOf": {}, "anyOf": {},
		"minLength": {}, "maxLength": {},
	}
	allowedChoiceSchemaKeys = map[string]struct{}{
		"const": {}, "title": {}, "description": {}, "type": {},
		"format": {}, "minLength": {}, "maxLength": {},
	}
)

func checkAllowedSchemaKeys(raw json.RawMessage, allowed map[string]struct{}) (map[string]json.RawMessage, error) {
	var rawMap map[string]json.RawMessage
	if json.Unmarshal(raw, &rawMap) != nil {
		return nil, errUnsupportedElicitation
	}
	for k := range rawMap {
		if _, ok := allowed[k]; !ok {
			return nil, errUnsupportedElicitation
		}
	}
	return rawMap, nil
}

func isSensitiveFormat(format string) bool {
	return strings.EqualFold(strings.TrimSpace(format), "password")
}

func validLengthBounds(minLen, maxLen *int) bool {
	if minLen != nil && (*minLen < 0 || *minLen > maxElicitationAnswerSize) {
		return false
	}
	if maxLen != nil && (*maxLen <= 0 || *maxLen > maxElicitationAnswerSize) {
		return false
	}
	if minLen != nil && maxLen != nil && *minLen > *maxLen {
		return false
	}
	return true
}

func checkLength(v string, minLen, maxLen *int) error {
	rc := utf8.RuneCountInString(v)
	if minLen != nil && rc < *minLen {
		return fmt.Errorf("answer must be at least %d characters", *minLen)
	}
	if maxLen != nil && rc > *maxLen {
		return fmt.Errorf("answer must be at most %d characters", *maxLen)
	}
	return nil
}

func filterSatisfiableOptions(opts []questionnaire.Option, allowed []string, minLen, maxLen *int) ([]questionnaire.Option, []string) {
	if minLen == nil && maxLen == nil {
		return opts, allowed
	}
	keptOpts := make([]questionnaire.Option, 0, len(opts))
	keptAllowed := make([]string, 0, len(allowed))
	for i, opt := range opts {
		if checkLength(opt.Value, minLen, maxLen) == nil {
			keptOpts = append(keptOpts, opt)
			keptAllowed = append(keptAllowed, allowed[i])
		}
	}
	return keptOpts, keptAllowed
}

func resolveArrayDefaultCollisions(opts []questionnaire.Option, allowed, defaults []string) error {
	if len(opts) == 0 || len(defaults) == 0 {
		return nil
	}
	customs := make(map[string]struct{})
	for _, d := range defaults {
		if slices.Contains(allowed, d) {
			continue
		}
		customs[questionnaire.CleanAnswer(d)] = struct{}{}
	}
	if len(customs) == 0 {
		return nil
	}
	used := make(map[string]struct{}, len(opts)+len(customs))
	for _, opt := range opts {
		used[questionnaire.AnswerLabel(cmp.Or(opt.Label, opt.Value))] = struct{}{}
	}
	for c := range customs {
		used[c] = struct{}{}
	}
	for i := range opts {
		disp := questionnaire.AnswerLabel(cmp.Or(opts[i].Label, opts[i].Value))
		if _, collides := customs[disp]; !collides {
			continue
		}
		if opts[i].Label == "" || opts[i].Label == opts[i].Value {
			return errUnsupportedElicitation
		}
		altLabel, ok := cleanInlineText(opts[i].Label+" ("+opts[i].Value+")", 1024)
		if !ok {
			return errUnsupportedElicitation
		}
		altDisp := questionnaire.AnswerLabel(altLabel)
		if altDisp == "" {
			return errUnsupportedElicitation
		}
		if _, exists := used[altDisp]; exists {
			return errUnsupportedElicitation
		}
		used[altDisp] = struct{}{}
		opts[i].Label = altLabel
	}
	return nil
}

func customBranchSatisfiable(minLen, maxLen, customMinLen, customMaxLen *int) bool {
	effMin := minLen
	if customMinLen != nil && (effMin == nil || *customMinLen > *effMin) {
		effMin = customMinLen
	}
	effMax := maxLen
	if customMaxLen != nil && (effMax == nil || *customMaxLen < *effMax) {
		effMax = customMaxLen
	}
	return effMin == nil || effMax == nil || *effMin <= *effMax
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
	rootMap, err := checkAllowedSchemaKeys(p.RequestedSchema, allowedRootSchemaKeys)
	if err != nil {
		return nil, errUnsupportedElicitation
	}
	if ap, exists := rootMap["additionalProperties"]; exists && string(bytes.TrimSpace(ap)) != "false" {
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
		message:    topMsg,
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
	if len(spec.items) == 1 && spec.message != "" && spec.message == spec.items[0].Text {
		spec.message = ""
	}
	return spec, nil
}

type rawChoice struct {
	Const       *string `json:"const"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Type        string  `json:"type"`
	Format      string  `json:"format"`
	MinLength   *int    `json:"minLength"`
	MaxLength   *int    `json:"maxLength"`
}

type rawItems struct {
	Type        string            `json:"type"`
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Format      string            `json:"format"`
	Enum        []string          `json:"enum"`
	EnumNames   []string          `json:"enumNames"`
	AnyOf       []json.RawMessage `json:"anyOf"`
	OneOf       []json.RawMessage `json:"oneOf"`
	MinLength   *int              `json:"minLength"`
	MaxLength   *int              `json:"maxLength"`
}

func parseChoices(rawChoices []json.RawMessage, exclusive bool) (opts []questionnaire.Option, allowed []string, allowCustom bool, customMinLen, customMaxLen *int, err error) {
	seenVal := make(map[string]struct{}, len(rawChoices))
	seenLabel := make(map[string]struct{}, len(rawChoices))
	for _, raw := range rawChoices {
		if _, err := checkAllowedSchemaKeys(raw, allowedChoiceSchemaKeys); err != nil {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		var c rawChoice
		if json.Unmarshal(raw, &c) != nil || isSensitiveFormat(c.Format) || !validLengthBounds(c.MinLength, c.MaxLength) {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		if c.Const == nil {
			if exclusive || c.Type != "string" || allowCustom {
				return nil, nil, false, nil, nil, errUnsupportedElicitation
			}
			if _, ok := cleanInlineText(c.Title, 1024); !ok {
				return nil, nil, false, nil, nil, errUnsupportedElicitation
			}
			if _, ok := cleanQuestionText(c.Description, 1024); !ok {
				return nil, nil, false, nil, nil, errUnsupportedElicitation
			}
			allowCustom = true
			customMinLen, customMaxLen = c.MinLength, c.MaxLength
			continue
		}
		if c.Type != "" && c.Type != "string" {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		val := *c.Const
		if !validOptionText(val, 1024) || checkLength(val, c.MinLength, c.MaxLength) != nil {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		if _, dup := seenVal[val]; dup {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		seenVal[val] = struct{}{}
		title, ok := cleanInlineText(c.Title, 1024)
		if !ok {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		desc, ok := cleanQuestionText(c.Description, 1024)
		if !ok {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		disp := questionnaire.AnswerLabel(cmp.Or(title, val))
		if disp == "" {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		if _, dup := seenLabel[disp]; dup {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
		seenLabel[disp] = struct{}{}
		opts = append(opts, questionnaire.Option{Value: val, Label: title, Description: desc})
		allowed = append(allowed, val)
		if len(opts) > maxElicitationOptions {
			return nil, nil, false, nil, nil, errUnsupportedElicitation
		}
	}
	if len(opts) == 0 {
		return nil, nil, false, nil, nil, errUnsupportedElicitation
	}
	return opts, allowed, allowCustom, customMinLen, customMaxLen, nil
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
	if _, err := checkAllowedSchemaKeys(raw, allowedFieldSchemaKeys); err != nil {
		return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
	}
	var s struct {
		Type        string            `json:"type"`
		Title       string            `json:"title"`
		Description string            `json:"description"`
		Format      string            `json:"format"`
		Enum        []string          `json:"enum"`
		EnumNames   []string          `json:"enumNames"`
		OneOf       []json.RawMessage `json:"oneOf"`
		AnyOf       []json.RawMessage `json:"anyOf"`
		Items       json.RawMessage   `json:"items"`
		MinLength   *int              `json:"minLength"`
		MaxLength   *int              `json:"maxLength"`
		MinItems    *int              `json:"minItems"`
		MaxItems    *int              `json:"maxItems"`
		UniqueItems *bool             `json:"uniqueItems"`
		Default     json.RawMessage   `json:"default"`
	}
	if json.Unmarshal(raw, &s) != nil || isSensitiveFormat(s.Format) {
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
		case title != "" && desc != "" && title != desc && len(title)+1+len(desc) <= 4096:
			questionText = title + "\n" + desc
		case desc != "":
			questionText = desc
		case title != "":
			questionText = title
		case topMsg != "":
			questionText = topMsg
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
		if len(s.Items) > 0 || s.MinItems != nil || s.MaxItems != nil || s.UniqueItems != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if len(s.Enum) > 0 && (len(s.OneOf) > 0 || len(s.AnyOf) > 0) || len(s.OneOf) > 0 && len(s.AnyOf) > 0 {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if !validLengthBounds(s.MinLength, s.MaxLength) {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		f.kind = fieldString
		f.minLen, f.maxLen = s.MinLength, s.MaxLength
		switch {
		case len(s.Enum) > 0:
			opts, allowed, err := parseEnumOptions(s.Enum, s.EnumNames)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, true
			f.noCustom, f.allowed = true, allowed
		case len(s.OneOf) > 0 || len(s.AnyOf) > 0:
			exclusive := len(s.OneOf) > 0
			choices := s.OneOf
			if !exclusive {
				choices = s.AnyOf
			}
			opts, allowed, allowCustom, cMin, cMax, err := parseChoices(choices, exclusive)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, !allowCustom
			f.noCustom, f.allowed = !allowCustom, allowed
			f.customMinLen, f.customMaxLen = cMin, cMax
		}
		if len(item.Options) > 0 {
			item.Options, f.allowed = filterSatisfiableOptions(item.Options, f.allowed, f.minLen, f.maxLen)
		}
		if f.noCustom {
			if len(f.allowed) == 0 {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
		} else if !customBranchSatisfiable(f.minLen, f.maxLen, f.customMinLen, f.customMaxLen) {
			if len(f.allowed) == 0 {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			f.noCustom, item.NoCustom = true, true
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
			} else if validElicitationText(def, maxElicitationAnswerSize, true) &&
				strings.TrimSpace(questionnaire.CleanAnswer(def)) != "" &&
				checkLength(def, f.minLen, f.maxLen) == nil &&
				(slices.Contains(f.allowed, def) || checkLength(def, f.customMinLen, f.customMaxLen) == nil) {
				item.Default = []string{def}
			}
		}

	case "array":
		if len(s.Items) == 0 || len(s.Enum) > 0 || len(s.OneOf) > 0 || len(s.AnyOf) > 0 || s.MinLength != nil || s.MaxLength != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if s.MinItems != nil && (*s.MinItems < 0 || *s.MinItems > 64) || s.MaxItems != nil && (*s.MaxItems <= 0 || *s.MaxItems > 64) {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if s.MinItems != nil && s.MaxItems != nil && *s.MinItems > *s.MaxItems {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if _, err := checkAllowedSchemaKeys(s.Items, allowedItemsSchemaKeys); err != nil {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		var it rawItems
		if json.Unmarshal(s.Items, &it) != nil || isSensitiveFormat(it.Format) || !validLengthBounds(it.MinLength, it.MaxLength) {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		f.kind = fieldStringArray
		f.minItems, f.maxItems = s.MinItems, s.MaxItems
		f.minLen, f.maxLen = it.MinLength, it.MaxLength
		item.MultiSelect = true
		if len(it.Enum) > 0 && (len(it.AnyOf) > 0 || len(it.OneOf) > 0) || len(it.AnyOf) > 0 && len(it.OneOf) > 0 {
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		switch {
		case len(it.Enum) > 0:
			if it.Type != "" && it.Type != "string" {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			opts, allowed, err := parseEnumOptions(it.Enum, it.EnumNames)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, true
			f.noCustom, f.allowed = true, allowed
		case len(it.AnyOf) > 0 || len(it.OneOf) > 0:
			if it.Type != "" && it.Type != "string" {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			exclusive := len(it.OneOf) > 0
			choices := it.OneOf
			if !exclusive {
				choices = it.AnyOf
			}
			opts, allowed, allowCustom, cMin, cMax, err := parseChoices(choices, exclusive)
			if err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
			item.Options, item.NoCustom = opts, !allowCustom
			f.noCustom, f.allowed = !allowCustom, allowed
			f.customMinLen, f.customMaxLen = cMin, cMax
		case it.Type == "string":
			item.NoCustom = false
		default:
			return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
		}
		if len(item.Options) > 0 {
			item.Options, f.allowed = filterSatisfiableOptions(item.Options, f.allowed, f.minLen, f.maxLen)
		}
		if !f.noCustom && !customBranchSatisfiable(f.minLen, f.maxLen, f.customMinLen, f.customMaxLen) {
			if len(f.allowed) == 0 {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			f.noCustom, item.NoCustom = true, true
		}
		if f.noCustom {
			minNeeded := 0
			if f.minItems != nil {
				minNeeded = *f.minItems
			}
			if f.required && minNeeded < 1 {
				minNeeded = 1
			}
			if len(f.allowed) == 0 || len(f.allowed) < minNeeded {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
		}
		if len(s.Default) > 0 && string(bytes.TrimSpace(s.Default)) != "null" {
			var defs []string
			if json.Unmarshal(s.Default, &defs) != nil {
				return elicitationField{}, questionnaire.Item{}, errUnsupportedElicitation
			}
			seenDef := make(map[string]struct{}, len(defs))
			for _, d := range defs {
				if _, dup := seenDef[d]; dup {
					continue
				}
				if !validElicitationText(d, maxElicitationAnswerSize, true) || checkLength(d, f.minLen, f.maxLen) != nil {
					continue
				}
				if f.noCustom {
					if slices.Contains(f.allowed, d) {
						seenDef[d] = struct{}{}
						item.Default = append(item.Default, d)
					}
				} else if strings.TrimSpace(questionnaire.CleanAnswer(d)) != "" &&
					(slices.Contains(f.allowed, d) || checkLength(d, f.customMinLen, f.customMaxLen) == nil) {
					seenDef[d] = struct{}{}
					item.Default = append(item.Default, d)
				}
			}
			if len(item.Default) > 64 || f.maxItems != nil && len(item.Default) > *f.maxItems {
				item.Default = nil
			}
			if err := resolveArrayDefaultCollisions(item.Options, f.allowed, item.Default); err != nil {
				return elicitationField{}, questionnaire.Item{}, err
			}
		}

	case "boolean":
		if len(s.Enum) > 0 || len(s.OneOf) > 0 || len(s.AnyOf) > 0 || len(s.Items) > 0 || s.MinLength != nil || s.MaxLength != nil || s.MinItems != nil || s.MaxItems != nil || s.UniqueItems != nil {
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
	f := questionnaire.NewForm(e.items, e.validateAnswers)
	f.SetMessage(e.message)
	return f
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
			if err := checkLength(v, f.minLen, f.maxLen); err != nil {
				return err
			}
			if !f.noCustom && !slices.Contains(f.allowed, v) {
				if err := checkLength(v, f.customMinLen, f.customMaxLen); err != nil {
					return err
				}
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
				if err := checkLength(v, f.minLen, f.maxLen); err != nil {
					return err
				}
				if !f.noCustom && !slices.Contains(f.allowed, v) {
					if err := checkLength(v, f.customMinLen, f.customMaxLen); err != nil {
						return err
					}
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

func validElicitationText(s string, maxBytes int, multiline bool) bool {
	if !utf8.ValidString(s) || len(s) > maxBytes {
		return false
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return false
		}
	}
	return true
}

func cleanQuestionText(s string, maxBytes int) (string, bool) {
	if !validElicitationText(s, maxBytes, true) {
		return "", false
	}
	return strings.TrimSpace(questionnaire.QuestionText(s)), true
}

func cleanInlineText(s string, maxBytes int) (string, bool) {
	if !validElicitationText(s, maxBytes, false) {
		return "", false
	}
	return strings.TrimSpace(questionnaire.QuestionText(s)), true
}

func validOptionText(s string, maxBytes int) bool {
	return strings.TrimSpace(s) != "" && validElicitationText(s, maxBytes, false)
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
