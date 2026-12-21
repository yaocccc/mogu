// Command mcp-dev serves a single development session with terminal prompts.
// Run with go run ./internal/daemon/mcp/cmd/mcp-dev
package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"

	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
	"github.com/yaocccc/mogu/internal/daemon/mcp/httpmcp"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	lines := make(chan string)
	ask := terminal(lines, os.Stdout)
	s, err := httpmcp.Listen(askquestion.Tool(func(string) askquestion.Host { return ask }))
	if err != nil {
		return err
	}
	defer s.Close()
	token, err := s.Issue("dev")
	if err != nil {
		return err
	}
	fmt.Printf("URL: %s\nAuthorization: Bearer %s\n", s.URL(), token)

	// One process-lifetime reader, independent of prompt cancellation.
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	<-ctx.Done()
	return nil
}

// The tool serializes calls for this session. Tag each reply so even a line
// started before withdrawal and submitted later cannot answer a new prompt.
func terminal(lines <-chan string, out io.Writer) askquestion.Host {
	var id uint64
	return func(ctx context.Context, _ string, qs []askquestion.Question) (askquestion.Response, error) {
		next := func() string {
			id++
			return strconv.FormatUint(id, 10) + ":"
		}
		var r askquestion.Response
		for _, q := range qs {
			fmt.Fprintln(out)
			if q.Label != "" {
				fmt.Fprintf(out, "[%q] ", q.Label)
			}
			fmt.Fprintf(out, "%q\n", q.Text)
			for i, option := range q.Options {
				fmt.Fprintf(out, "%d. %q\n", i+1, option)
			}
			answer, err := reply(ctx, lines, out, next(), q)
			if err != nil {
				fmt.Fprintln(out, "Withdrawn.")
				return askquestion.Response{}, err
			}
			if len(answer) == 0 {
				return askquestion.Response{Cancelled: true}, nil
			}
			r.Answers = append(r.Answers, answer)
		}
		fmt.Fprintln(out, "Review answers:")
		for i, answer := range r.Answers {
			fmt.Fprintf(out, "%q: %q\n", qs[i].Text, answer)
		}
		prefix := next()
		fmt.Fprintf(out, "Confirm with %s/send, or %s/cancel.\n", prefix, prefix)
		answer, err := reply(ctx, lines, out, prefix, askquestion.Question{})
		if err != nil {
			return askquestion.Response{}, err
		}
		if len(answer) != 1 || answer[0] != "/send" {
			return askquestion.Response{Cancelled: true}, nil
		}
		return r, nil
	}
}

func reply(ctx context.Context, lines <-chan string, out io.Writer, prefix string, q askquestion.Question) ([]string, error) {
	if q.MultiSelect {
		fmt.Fprintln(out, "Separate multiple option numbers with commas.")
	}
	for {
		fmt.Fprintf(out, "Reply %s<number or text>, %s=literal or %s/cancel\n", prefix, prefix, prefix)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case line, ok := <-lines:
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if !ok {
				return nil, io.EOF
			}
			value, current := strings.CutPrefix(line, prefix)
			if !current {
				continue
			}
			if value == "/cancel" {
				return nil, nil
			}
			if q.MultiSelect || !strings.Contains(value, ",") {
				var selected []string
				for part := range strings.SplitSeq(value, ",") {
					n, err := strconv.Atoi(strings.TrimSpace(part))
					if err != nil || n < 1 || n > len(q.Options) {
						selected = nil
						break
					}
					if !slices.Contains(selected, q.Options[n-1]) {
						selected = append(selected, q.Options[n-1])
					}
				}
				if len(selected) > 0 {
					return selected, nil
				}
			}
			value = strings.TrimPrefix(value, "=")
			if strings.TrimSpace(value) != "" {
				return []string{value}, nil
			}
		}
	}
}
