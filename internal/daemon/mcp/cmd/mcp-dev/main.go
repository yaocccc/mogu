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
		var r askquestion.Response
		for _, q := range qs {
			id++
			prefix := strconv.FormatUint(id, 10) + ":"
			fmt.Fprintf(out, "\n%q\n", q.Text)
			for i, option := range q.Options {
				fmt.Fprintf(out, "%d. %q\n", i+1, option)
			}
			answer, err := reply(ctx, lines, out, prefix, q.Options)
			if err != nil {
				fmt.Fprintln(out, "Withdrawn.")
				return askquestion.Response{}, err
			}
			if answer == "" {
				return askquestion.Response{Cancelled: true}, nil
			}
			r.Answers = append(r.Answers, answer)
		}
		return r, nil
	}
}

func reply(ctx context.Context, lines <-chan string, out io.Writer, prefix string, options []string) (string, error) {
	for {
		fmt.Fprintf(out, "Reply %s<number or text>, %s=literal or %s/cancel\n", prefix, prefix, prefix)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case line, ok := <-lines:
			if err := ctx.Err(); err != nil {
				return "", err
			}
			if !ok {
				return "", io.EOF
			}
			value, current := strings.CutPrefix(line, prefix)
			if !current {
				continue
			}
			if value == "/cancel" {
				return "", nil
			}
			if n, err := strconv.Atoi(value); err == nil && n > 0 && n <= len(options) {
				return options[n-1], nil
			}
			value = strings.TrimPrefix(value, "=")
			if strings.TrimSpace(value) != "" {
				return value, nil
			}
		}
	}
}
