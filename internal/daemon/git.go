package daemon

import (
	"bytes"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Ported from pi-goui internal/core/ui/git.go: a bounded, read-only query
// (no optional locks, no fsmonitor, no prompts, no auto gc) whose parent
// GIT_* overrides and daemon secrets never reach the child.
const (
	gitQueryTimeout = 2 * time.Second
	gitOutputLimit  = 256 << 10
)

// Line counts (Dashboard worktree card) are a separate, heavier query: they
// run only on request, never for SessionMeta.Git, and a finished result is
// shared for gitLinesTTL across clients (at most gitLinesCacheMax entries).
var (
	gitLinesTTL      = 2 * time.Second
	gitLinesCacheMax = 32
	// gitQueryObserver sees every Git argv (tests only). Atomic: a query
	// goroutine may still run while a test installs or clears it.
	gitQueryObserver atomic.Pointer[func(args []string)]
)

// gitFlight coalesces concurrent queries for one directory and kind. For the
// plain status, requests that arrive while a query runs share exactly one
// follow-up query, so nobody receives a status that was read before they
// asked. Line counts (cached) instead join the running query: its result is
// at least as fresh as a cache hit, so concurrent Dashboard clients share one
// status+numstat run. A line-count entry stays in the map after its query as
// a short-lived cache.
type gitFlight struct {
	waiters, again []func(*view.GitStatus)
	running        bool
	info           *view.GitStatus
	at             time.Time // completion of info; zero when not cached
}

// gitLinesKey keeps line-count flights apart from plain status flights; a
// path never contains NUL.
func gitLinesKey(cwd string) string { return cwd + "\x00lines" }

// gitStatusFor serves fs.git: withLines adds worktree line counts.
func (s *Server) gitStatusFor(cwd string, withLines bool, fn func(*view.GitStatus)) {
	if !withLines {
		s.gitStatus(cwd, fn)
		return
	}
	s.gitRun(gitLinesKey(cwd), func(ctx context.Context) *view.GitStatus { return readGitStatusLines(ctx, cwd) }, true, fn)
}

func (s *Server) gitDirectory(cwd string) (string, error) {
	if cwd == "" {
		cwd = s.cfg.Cwd
	}
	if cwd == "~" || strings.HasPrefix(cwd, "~/") {
		cwd = s.info.Home + strings.TrimPrefix(cwd, "~")
	}
	if !filepath.IsAbs(cwd) {
		return "", problem(proto.CodeBadRequest, "expected absolute directory path")
	}
	return directory(filepath.Clean(cwd))
}

// gitStatus calls fn (from another goroutine) with the status of cwd: nil when
// cwd is not in a work tree, Git is unavailable or the query failed.
func (s *Server) gitStatus(cwd string, fn func(*view.GitStatus)) {
	s.gitRun(cwd, func(ctx context.Context) *view.GitStatus { return readGitStatus(ctx, cwd) }, false, fn)
}

func (s *Server) gitRun(key string, read func(context.Context) *view.GitStatus, cache bool, fn func(*view.GitStatus)) {
	s.gitMu.Lock()
	f := s.gitFlights[key]
	if f != nil && f.running {
		if cache {
			f.waiters = append(f.waiters, fn)
		} else {
			f.again = append(f.again, fn)
		}
		s.gitMu.Unlock()
		return
	}
	if f != nil && !f.at.IsZero() && time.Since(f.at) < gitLinesTTL {
		info := cloneGit(f.info)
		s.gitMu.Unlock()
		fn(info)
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		s.gitMu.Unlock()
		fn(nil)
		return
	}
	s.wg.Add(1)
	s.mu.Unlock()
	if s.gitFlights == nil {
		s.gitFlights = map[string]*gitFlight{}
	}
	f = &gitFlight{waiters: []func(*view.GitStatus){fn}, running: true}
	s.gitFlights[key] = f
	s.gitMu.Unlock()
	go func() {
		defer s.wg.Done()
		for {
			info := read(s.ctx)
			s.gitMu.Lock()
			waiters := f.waiters
			f.waiters, f.again = f.again, nil
			more := len(f.waiters) > 0
			if !more {
				f.running = false
				if cache && s.ctx.Err() == nil {
					f.info, f.at = info, time.Now()
					s.pruneGitCacheLocked()
				} else if s.gitFlights[key] == f {
					delete(s.gitFlights, key)
				}
			}
			s.gitMu.Unlock()
			for _, w := range waiters {
				w(cloneGit(info))
			}
			if !more {
				return
			}
		}
	}()
}

// pruneGitCacheLocked drops expired line-count results and keeps at most
// gitLinesCacheMax of the newest ones.
func (s *Server) pruneGitCacheLocked() {
	var cached []string
	for k, f := range s.gitFlights {
		if f.running || f.at.IsZero() {
			continue
		}
		if time.Since(f.at) >= gitLinesTTL {
			delete(s.gitFlights, k)
			continue
		}
		cached = append(cached, k)
	}
	for len(cached) > gitLinesCacheMax {
		oldest := 0
		for i, k := range cached {
			if s.gitFlights[k].at.Before(s.gitFlights[cached[oldest]].at) {
				oldest = i
			}
		}
		delete(s.gitFlights, cached[oldest])
		cached = append(cached[:oldest], cached[oldest+1:]...)
	}
}

func cloneGit(g *view.GitStatus) *view.GitStatus {
	if g == nil {
		return nil
	}
	c := *g
	return &c
}

func readGitStatus(parent context.Context, cwd string) *view.GitStatus {
	ctx, cancel := context.WithTimeout(parent, gitQueryTimeout)
	defer cancel()
	info := readGitStatusContext(ctx, cwd)
	if info != nil {
		// The plain status (SessionMeta.Git, footer) carries no Dashboard fields.
		info.Truncated, info.ChangedFiles = false, 0
	}
	return info
}

// readGitStatusLines adds pi-goui's worktree line counts to the status.
func readGitStatusLines(parent context.Context, cwd string) *view.GitStatus {
	ctx, cancel := context.WithTimeout(parent, gitQueryTimeout)
	defer cancel()
	info := readGitStatusContext(ctx, cwd)
	if info != nil {
		readGitLines(ctx, cwd, info)
	}
	return info
}

func readGitStatusContext(ctx context.Context, cwd string) *view.GitStatus {
	data, truncated, err := gitQuery(ctx, cwd, "status", "--porcelain=v1", "--branch", "-z", "--untracked-files=normal")
	if err != nil {
		return nil
	}
	info := parseGitStatus(data, truncated)
	if info != nil && info.Branch == "HEAD (detached)" {
		if hash, cut, err := gitQuery(ctx, cwd, "rev-parse", "--short=8", "HEAD"); err == nil && !cut {
			if short := strings.TrimSpace(string(hash)); isGitHash(short) {
				info.Branch = short
			}
		}
	}
	return info
}

// Ported from pi-goui readGitLines: sum HEAD→index and index→worktree text
// counts (not the net diff from HEAD). This works on unborn branches and
// excludes untracked files and submodules. Conflicts or a failed/capped diff
// leave LinesKnown false rather than report partial totals. A capped status
// may hide changes, so both diffs then run regardless of its counts.
func readGitLines(ctx context.Context, cwd string, info *view.GitStatus) {
	if info.Conflicts > 0 {
		return // an unmerged index has no single staged baseline
	}
	var added, deleted int
	for i, count := range [2]int{info.Staged, info.Modified} {
		if count == 0 && !info.Truncated {
			continue
		}
		args := []string{"diff", "--numstat", "-z", "--no-ext-diff", "--no-textconv", "--no-color", "--no-relative", "--ignore-submodules=all", "--find-renames", "-l256"}
		if i == 0 {
			args = append(args, "--cached")
		}
		data, cut, err := gitQuery(ctx, cwd, append(args, "--")...)
		if err != nil || cut || !addGitNumstat(data, &added, &deleted) {
			return
		}
	}
	info.AddedLines, info.DeletedLines, info.LinesKnown = added, deleted, true
}

func addGitNumstat(data []byte, added, deleted *int) bool {
	for len(data) > 0 {
		record, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			return false
		}
		a, fields, hasAdded := bytes.Cut(record, []byte{'\t'})
		d, path, hasDeleted := bytes.Cut(fields, []byte{'\t'})
		if !hasAdded || !hasDeleted {
			return false
		}
		if len(path) == 0 {
			// A rename/copy has an empty path field followed by two NUL paths.
			for range 2 {
				path, rest, ok = bytes.Cut(rest, []byte{0})
				if !ok || len(path) == 0 {
					return false
				}
			}
		}
		data = rest
		if string(a) == "-" && string(d) == "-" { // binary file
			continue
		}
		an, ae := strconv.Atoi(string(a))
		dn, de := strconv.Atoi(string(d))
		if ae != nil || de != nil || an < 0 || dn < 0 || an > math.MaxInt-*added || dn > math.MaxInt-*deleted {
			return false
		}
		*added += an
		*deleted += dn
	}
	return true
}

// Keep draining after the cap: a large status result cannot deadlock Git or
// grow memory without bound. Only complete NUL records are parsed.
type cappedGitOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *cappedGitOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := max(0, b.limit-b.buf.Len())
	if len(p) > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	_, _ = b.buf.Write(p)
	return n, nil
}

func gitEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(strings.ToUpper(name), "GIT_") || name == proto.EnvToken {
			continue
		}
		env = append(env, entry)
	}
	return append(env, "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
}

func gitQuery(ctx context.Context, cwd string, args ...string) ([]byte, bool, error) {
	argv := append([]string{"--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "gc.auto=0", "-C", cwd}, args...)
	cmd := exec.CommandContext(ctx, "git", argv...)
	cmd.Env = gitEnvironment()
	if len(args) > 0 && args[0] == "diff" {
		// Do not fetch missing blobs when counting lines in partial clones.
		cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1")
	}
	if observe := gitQueryObserver.Load(); observe != nil {
		(*observe)(args)
	}
	stdout := &cappedGitOutput{limit: gitOutputLimit}
	cmd.Stdout = stdout
	cmd.Stderr = &cappedGitOutput{limit: 4096} // never reported: may hold private paths
	cmd.WaitDelay = 250 * time.Millisecond
	if err := cmd.Run(); err != nil {
		return nil, false, err
	}
	return stdout.buf.Bytes(), stdout.truncated, nil
}

func isGitHash(s string) bool {
	if len(s) < 4 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func parseGitStatus(data []byte, truncated bool) *view.GitStatus {
	records := bytes.Split(data, []byte{0})
	// The final item is either empty or a capped, incomplete record.
	if len(records) < 2 {
		return nil
	}
	records = records[:len(records)-1]
	header := string(records[0])
	if !strings.HasPrefix(header, "## ") {
		return nil
	}
	branch := strings.TrimPrefix(header, "## ")
	for _, prefix := range []string{"No commits yet on ", "Initial commit on "} {
		branch = strings.TrimPrefix(branch, prefix)
	}
	if branch == "HEAD (no branch)" {
		branch = "HEAD (detached)"
	} else {
		branch, _, _ = strings.Cut(branch, "...")
	}
	// Counts of a capped listing are lower bounds.
	info := &view.GitStatus{Branch: branch, Truncated: truncated}
	for i := 1; i < len(records); i++ {
		record := records[i]
		if len(record) < 3 || record[2] != ' ' {
			continue
		}
		x, y := record[0], record[1]
		switch string(record[:2]) {
		case "??":
			info.Untracked++
		case "!!":
			continue
		case "DD", "AU", "UD", "UA", "DU", "AA", "UU":
			info.Conflicts++
		default:
			if x != ' ' {
				info.Staged++
			}
			if y != ' ' {
				info.Modified++
			}
		}
		// Count each status entry once even if its index and worktree both
		// changed; normal untracked mode reports an untracked directory once.
		info.ChangedFiles++
		// In porcelain v1 -z, rename/copy destination precedes its source path.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
	return info
}
