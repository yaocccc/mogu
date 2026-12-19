package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/daemon/mcp/askquestion"
)

func TestAnswersAndRefusal(t *testing.T) {
	lines := make(chan string, 4)
	for _, line := range []string{"1:2", "2:blue", "3:=1", "4:/cancel"} {
		lines <- line
	}
	close(lines)
	var out strings.Builder
	ask := terminal(lines, &out)
	q := askquestion.Question{Text: "Color?\r", Options: []string{"green", "red"}}
	r, err := ask(t.Context(), "dev", []askquestion.Question{q, {Text: "Why?"}, q})
	if err != nil || !slices.Equal(r.Answers, []string{"red", "blue", "1"}) {
		t.Fatalf("answers: %+v, %v", r, err)
	}
	if !strings.Contains(out.String(), `2. "red"`) || strings.Contains(out.String(), "\r") {
		t.Fatalf("display: %q", out.String())
	}
	r, err = ask(t.Context(), "dev", []askquestion.Question{q})
	if err != nil || !r.Cancelled || len(r.Answers) != 0 {
		t.Fatalf("refusal: %+v, %v", r, err)
	}
}

func TestWithdrawAndResume(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lines := make(chan string, 2)
		var out strings.Builder
		ask := terminal(lines, &out)
		qs := []askquestion.Question{{Text: "Ready?"}}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() {
			_, err := ask(ctx, "dev", qs)
			done <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) || !strings.Contains(out.String(), "Withdrawn") {
			t.Fatalf("withdrawal: %v, %q", err, out.String())
		}
		lines <- "1:late"
		lines <- "2:yes"
		close(lines)
		r, err := ask(t.Context(), "dev", qs)
		if err != nil || !slices.Equal(r.Answers, []string{"yes"}) {
			t.Fatalf("next answer: %+v, %v", r, err)
		}
	})
}
