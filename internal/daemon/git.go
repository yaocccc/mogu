package daemon

import (
	"bytes"
	"cmp"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/maputil"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/view"
)

// Git queries are bounded and read-only (no optional locks, fsmonitor,
// prompts or auto gc). Parent GIT_* overrides and daemon secrets never
// reach the child.
const (
	gitQueryTimeout = 2 * time.Second
	gitOutputLimit  = 256 << 10
)

// Line counts (worktree card and branch labels) are a separate, heavier query: they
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
// at least as fresh as a cache hit, so concurrent line-count requests share one
// status+numstat run. A line-count entry stays in the map after its query as
// a short-lived cache.
type gitFlight struct {
	waiters, again []func(*view.GitStatus)
	running        bool
	info           *view.GitStatus
	at             time.Time // completion of info; zero when not cached
}

// Directory input to fs.git and to native session creation has the
// same defaults and home expansion. Creation fingerprints it before stat.
func (s *Server) expandCwd(cwd string) string {
	cwd = cmp.Or(cwd, s.cfg.Cwd)
	if cwd == "~" || strings.HasPrefix(cwd, "~/") {
		return s.info.Home + cwd[1:]
	}
	return cwd
}

func (s *Server) existingDirectory(cwd string) (string, error) {
	cwd = s.expandCwd(cwd)
	if !filepath.IsAbs(cwd) {
		return "", problem(proto.CodeBadRequest, "expected absolute directory path")
	}
	return directory(filepath.Clean(cwd))
}

// requestGit refreshes Meta.Git outside the actor; only a change publishes.
func (h *handle) requestGit() {
	cwd := h.state.Cwd
	if !filepath.IsAbs(cwd) || h.s.ctx == nil {
		return
	}
	h.gitAsked++
	seq := h.gitAsked
	h.s.gitStatusFor(cwd, false, func(g *view.GitStatus) {
		// Don't block a shared query on this actor. Track via s.wg so Close waits cleanly.
		h.s.mu.Lock()
		if h.s.ctx.Err() != nil {
			h.s.mu.Unlock()
			return
		}
		h.s.wg.Go(func() {
			h.post(func() {
				// A later request never receives an older status: ignore
				// answers that arrive after a newer one was applied.
				if seq <= h.gitSeen || h.state.Cwd != cwd {
					return
				}
				h.gitSeen = seq
				if !samePtr(h.git, g) {
					h.git = g
					h.refreshPresentation()
				}
			})
		})
		h.s.mu.Unlock()
	})
}

// gitStatusFor serves fs.git and session metadata. Clients can request
// line counts through fs.git, sharing a short-lived cache.
func (s *Server) gitStatusFor(cwd string, withLines bool, fn func(*view.GitStatus)) {
	key := cwd
	if withLines {
		key += "\x00lines" // NUL cannot occur in a directory name
	}
	s.gitMu.Lock()
	f := s.gitFlights[key]
	if f != nil && f.running {
		if withLines {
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
	f = &gitFlight{waiters: []func(*view.GitStatus){fn}, running: true}
	maputil.Put(&s.gitFlights, key, f)
	s.gitMu.Unlock()
	go func() {
		defer s.wg.Done()
		for {
			info := readGitStatus(s.ctx, cwd, withLines)
			s.gitMu.Lock()
			waiters := f.waiters
			f.waiters, f.again = f.again, nil
			more := len(f.waiters) > 0
			if !more {
				f.running = false
				if withLines && s.ctx.Err() == nil {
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
		oldest := slices.MinFunc(cached, func(a, b string) int { return s.gitFlights[a].at.Compare(s.gitFlights[b].at) })
		delete(s.gitFlights, oldest)
		cached = slices.DeleteFunc(cached, func(k string) bool { return k == oldest })
	}
}

func cloneGit(g *view.GitStatus) *view.GitStatus {
	if g == nil {
		return nil
	}
	return new(*g)
}

// readGitStatus optionally includes worktree line counts.
func readGitStatus(parent context.Context, cwd string, withLines bool) *view.GitStatus {
	ctx, cancel := context.WithTimeout(parent, gitQueryTimeout)
	defer cancel()
	data, truncated, err := gitQuery(ctx, cwd, "status", "--porcelain=v1", "--branch", "-z", "--untracked-files=normal")
	if err != nil {
		return nil
	}
	info := parseGitStatus(data, truncated)
	if info == nil {
		return nil
	}
	if info.Branch == "HEAD (detached)" {
		if hash, cut, err := gitQuery(ctx, cwd, "rev-parse", "--short=8", "HEAD"); err == nil && !cut {
			if short := strings.TrimSpace(string(hash)); isGitHash(short) {
				info.Branch = short
			}
		}
	}
	if withLines {
		readGitLines(ctx, cwd, info)
	} else {
		// SessionMeta.Git carries no line-count fields.
		info.Truncated, info.ChangedFiles = false, 0
	}
	return info
}

// readGitLines sums HEAD→index and index→worktree text counts (not
// the net diff from HEAD). This works on unborn branches and
// excludes untracked files and submodules. Conflicts or a failed/capped diff
// leave LinesKnown false rather than report partial totals. A capped status
// may hide changes, so both diffs then run regardless of its counts.
func readGitLines(ctx context.Context, cwd string, info *view.GitStatus) {
	if info.Conflicts > 0 {
		return // an unmerged index has no single staged baseline
	}
	if info.Truncated {
		// A conflict beyond the status cap can appear as ordinary added
		// lines in numstat. Check the whole repo even from a subdirectory.
		unmerged, cut, err := gitQuery(ctx, cwd, "ls-files", "--unmerged", "-z", "--", ":/")
		if err != nil || cut || len(unmerged) != 0 {
			return
		}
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
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.HasPrefix(strings.ToUpper(name), "GIT_") || name == proto.EnvToken
	})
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
	return len(s) >= 4 && len(s) <= 64 && !strings.ContainsFunc(s, func(c rune) bool {
		return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f')
	})
}

func parseGitStatus(data []byte, truncated bool) *view.GitStatus {
	// Only consume NUL-terminated records. A capped tail can be incomplete.
	header, data, ok := bytes.Cut(data, []byte{0})
	if !ok || !bytes.HasPrefix(header, []byte("## ")) {
		return nil
	}
	branch := string(header[3:])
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
	for {
		record, rest, ok := bytes.Cut(data, []byte{0})
		if !ok {
			return info
		}
		data = rest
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
			_, data, _ = bytes.Cut(data, []byte{0})
		}
	}
}
