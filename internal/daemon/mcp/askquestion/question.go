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
	Text    string   `json:"question"`
	Options []string `json:"options,omitempty"`
}

type input struct {
	Questions []Question `json:"questions"`
}

// Response contains one answer per question, in order. Set Cancelled instead
// for an explicit user refusal; no partial answers will be returned.
type Response struct {
	Cancelled bool     `json:"cancelled"`
	Answers   []string `json:"answers,omitempty"`
}

// Host presents the questions and waits for a response. On ctx.Done it must
// withdraw the prompt and return promptly. The tool imposes no answer deadline.
type Host func(ctx context.Context, session string, questions []Question) (Response, error)

const schema = `{
  "type":"object", "additionalProperties":false, "required":["questions"],
  "properties":{"questions":{
    "type":"array", "minItems":1, "maxItems":16,
    "items":{
      "type":"object", "additionalProperties":false, "required":["question"],
      "properties":{
        "question":{"type":"string", "minLength":1, "maxLength":4096, "description":"Nonblank prompt, up to 4096 UTF-8 bytes."},
        "options":{
          "type":"array", "minItems":1, "maxItems":16,
          "description":"Suggested choices, each nonblank and up to 1024 UTF-8 bytes. Omit for free text.",
          "items":{"type":"string", "minLength":1, "maxLength":1024}
        }
      }
    }
  }}
}`

// Tool binds a Host once per session. Return nil from bind to hide the tool.
func Tool(bind func(string) Host) mcp.Tool {
	const description = "Ask the user one or more questions (16 KiB total) and receive answers in order, or a refusal."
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
		// The schema checks shape and counts. Its maxLength counts Unicode
		// characters, not the byte limits of the host questionnaire.
		for _, q := range in.Questions {
			if !valid(q.Text, 4096, true) {
				return mcp.Result{}, errors.New("invalid question text")
			}
			for _, opt := range q.Options {
				if !valid(opt, 1024, false) {
					return mcp.Result{}, errors.New("invalid option text")
				}
			}
		}
		if data, _ := json.Marshal(in); len(data) > 16<<10 {
			return mcp.Result{}, errors.New("questionnaire exceeds 16 KiB")
		}
		if _, busy := pending.LoadOrStore(call.Session, struct{}{}); busy {
			return mcp.Result{}, errors.New("a questionnaire is already pending for this session")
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
		return r.result(len(in.Questions))
	}
}

func valid(s string, maxBytes int, multiline bool) bool {
	if len(s) > maxBytes || strings.TrimSpace(s) == "" || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if multiline && (r == '\n' || r == '\r' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return false
		}
	}
	return true
}

func (r Response) result(count int) (mcp.Result, error) {
	if r.Cancelled {
		return mcp.Result{Text: "User declined to answer.", Structured: Response{Cancelled: true}}, nil
	}
	if len(r.Answers) != count {
		return mcp.Result{}, errors.New("expected one answer per question")
	}
	lines := make([]string, count)
	for i, a := range r.Answers {
		if !valid(a, 8192, true) {
			return mcp.Result{}, errors.New("invalid answer text")
		}
		lines[i] = fmt.Sprintf("%d. %s", i+1, a)
	}
	if data, _ := json.Marshal(r); len(data) > 64<<10 {
		return mcp.Result{}, errors.New("answers exceed 64 KiB")
	}
	return mcp.Result{Text: strings.Join(lines, "\n"), Structured: r}, nil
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
