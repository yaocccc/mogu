// Package askquestion implements an interactive, ordered questionnaire tool.
package askquestion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

// Question accepts free text even when options are suggested.
type Question struct {
	Text        string   `json:"question"`
	Label       string   `json:"label,omitempty"`
	Options     []string `json:"options,omitempty"`
	MultiSelect bool     `json:"multiSelect,omitempty"`
}

type input struct {
	Questions []Question `json:"questions"`
}

// Response contains one list per question, in order. Single-answer questions
// require exactly one value. Cancelled discards the entire batch.
type Response struct {
	Cancelled bool
	Answers   [][]string
}

// Host presents the questions and waits for final confirmation. On ctx.Done it must
// withdraw the prompt and return promptly. The tool imposes no answer deadline.
type Host func(ctx context.Context, session string, questions []Question) (Response, error)

const batching = "Put all questions in one call. Calls made in parallel in the same session are rejected, not queued."

const schema = `{
  "type":"object", "additionalProperties":false, "required":["questions"],
  "properties":{"questions":{
    "type":"array", "minItems":1, "maxItems":16,
    "description":"Ask these together. The entire input must fit in 16384 UTF-8 bytes of normalized compact JSON.",
    "items":{
      "type":"object", "additionalProperties":false, "required":["question"],
      "properties":{
        "question":{"type":"string", "description":"Nonblank prompt, up to 4096 UTF-8 bytes. May span multiple lines. No bidi embeddings, overrides or isolates."},
        "label":{"type":"string", "description":"Optional short tab name, up to 128 UTF-8 bytes on one line."},
        "multiSelect":{"type":"boolean", "description":"Allow multiple suggestions and/or multiple free-text answers (up to 64 selections total). Returns a nonempty array of strings instead of a single string."},
        "options":{
          "type":"array", "minItems":1, "maxItems":16,
          "description":"Optional suggestions, not a restriction on free text.",
          "items":{"type":"string", "description":"Nonblank suggestion, up to 1024 UTF-8 bytes. No control characters (including tab, CR and LF) or bidi embeddings, overrides or isolates."}
        }
      }
    }
  }}
}`

// Tool binds a Host once per session. Return nil from bind to hide the tool.
func Tool(bind func(string) Host) mcp.Tool {
	const description = "For a user decision or clarification, use this tool instead of asking in your reply. " +
		"It blocks until the user confirms all answers or declines. Options are suggestions; free text is always allowed. " +
		"Answers follow question order: a string per question, or an array of strings for multiSelect. " +
		batching + " Limits in UTF-8 bytes: 4096 per question, 1024 per option, 8192 per cleaned answer; " +
		"16384 for the full input and 65536 for the full cleaned response. Both totals use normalized compact JSON, " +
		"counting keys, punctuation and all escapes, including HTML escapes."
	// A new binding may arrive while the previous host is still withdrawing.
	var pending sync.Map
	return mcp.NewTool("ask_question", description, json.RawMessage(schema), func(session string) mcp.Handler[input] {
		if bind == nil {
			return nil
		}
		return handler(&pending, bind(session))
	})
}

func handler(pending *sync.Map, host Host) mcp.Handler[input] {
	if host == nil {
		return nil
	}
	return func(ctx context.Context, call mcp.Call, in input) (mcp.Result, error) {
		// The schema checks shape and counts; string limits count bytes, not code points.
		for i, q := range in.Questions {
			if err := validateText(fmt.Sprintf("questions[%d].question", i), q.Text, 4096, true); err != nil {
				return mcp.Result{}, err
			}
			if q.Label != "" {
				if err := validateText(fmt.Sprintf("questions[%d].label", i), q.Label, 128, false); err != nil {
					return mcp.Result{}, err
				}
			}
			for j, opt := range q.Options {
				if err := validateText(fmt.Sprintf("questions[%d].options[%d]", i, j), opt, 1024, false); err != nil {
					return mcp.Result{}, err
				}
			}
		}
		data, _ := json.Marshal(in)
		if err := checkBytes("questions (input JSON)", len(data), 16<<10); err != nil {
			return mcp.Result{}, err
		}
		if _, busy := pending.LoadOrStore(call.Session, struct{}{}); busy {
			return mcp.Result{}, errors.New("Wait for the current questionnaire in this session to finish. " + batching)
		}
		defer pending.Delete(call.Session)
		if call.Progress != nil && ctx.Err() == nil {
			defer reportProgress(ctx, call.Progress)()
		}
		if err := ctx.Err(); err != nil {
			return mcp.Result{}, err
		}
		r, err := host(ctx, call.Session, in.Questions)
		if ctx.Err() != nil {
			return mcp.Result{}, ctx.Err()
		}
		if err != nil {
			return mcp.Result{}, errors.New("could not collect answers")
		}
		return r.result(in.Questions)
	}
}

func checkBytes(field string, size, limit int) error {
	if size > limit {
		return fmt.Errorf("%s: %d UTF-8 bytes (limit %d, over by %d bytes)", field, size, limit, size-limit)
	}
	return nil
}

func disallowed(r rune, multiline bool) bool {
	if multiline && (r == '\n' || r == '\r' || r == '\t') {
		return false
	}
	// Reject bidi embeddings, overrides and isolates, not ordinary format characters.
	return unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069'
}

func checkField(field, s string, limit int) error {
	if err := checkBytes(field, len(s), limit); err != nil {
		return err
	}
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("%s must not be blank", field)
	}
	return nil
}

func validateText(field, s string, limit int, multiline bool) error {
	if err := checkField(field, s, limit); err != nil {
		return err
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s must be valid UTF-8", field)
	}
	for _, r := range s {
		if disallowed(r, multiline) {
			return fmt.Errorf("%s: character %U is not allowed", field, r)
		}
	}
	return nil
}

// CleanAnswer removes characters that cannot be returned as answer text.
func CleanAnswer(s string) string {
	return strings.Map(func(r rune) rune {
		if disallowed(r, true) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
}

// Validate lets a host offer corrections instead of accepting a batch that
// cannot be returned to the caller.
func (r Response) Validate(qs []Question) error {
	_, err := r.result(qs)
	return err
}

func (r Response) result(qs []Question) (mcp.Result, error) {
	if r.Cancelled {
		return mcp.Result{Text: "User declined to answer.", Structured: map[string]any{"cancelled": true}}, nil
	}
	count := len(qs)
	if len(r.Answers) != count {
		return mcp.Result{}, fmt.Errorf("answer count: expected %d, received %d", count, len(r.Answers))
	}
	answers := make([]any, count)
	lines := make([]string, count)
	for i, values := range r.Answers {
		if len(values) == 0 || len(values) > 1 && !qs[i].MultiSelect || len(values) > 64 {
			return mcp.Result{}, fmt.Errorf("answers[%d]: invalid number of selections", i)
		}
		clean := make([]string, len(values))
		for j, value := range values {
			clean[j] = CleanAnswer(value)
			if err := checkField(fmt.Sprintf("answers[%d]", i), clean[j], 8192); err != nil {
				return mcp.Result{}, err
			}
		}
		answers[i] = clean[0]
		label := clean[0]
		if qs[i].MultiSelect {
			answers[i] = clean
			data, _ := json.Marshal(clean)
			label = string(data)
		}
		lines[i] = fmt.Sprintf("%d. %s", i+1, label)
	}
	out := map[string]any{"cancelled": false, "answers": answers}
	data, _ := json.Marshal(out)
	if err := checkBytes("answers (response JSON)", len(data), 64<<10); err != nil {
		return mcp.Result{}, err
	}
	return mcp.Result{Text: strings.Join(lines, "\n"), Structured: out}, nil
}

// Progress is optional. A reporting failure stops updates, not the question.
func reportProgress(ctx context.Context, send func(float64, string) error) func() {
	const message = "Waiting for user input"
	if send(0, message) != nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(20 * time.Second)
		defer tick.Stop()
		for n := 1; ; n++ {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if ctx.Err() != nil || send(float64(n), message) != nil {
					return
				}
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}
