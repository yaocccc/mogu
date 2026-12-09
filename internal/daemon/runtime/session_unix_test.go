//go:build unix

package runtime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sessionFixture(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	root := t.TempDir()
	agent := filepath.Join(root, "agent")
	if err := os.Mkdir(agent, 0700); err != nil {
		t.Fatal(err)
	}
	return agent, filepath.Join(root, "session.jsonl")
}
func expectSessionBusy(t *testing.T, agent, path string) SessionStatus {
	t.Helper()
	l, err := AcquireSession(agent, path)
	if l != nil {
		_ = l.Close()
		t.Fatal("second writer acquired session")
	}
	var busy *SessionBusyError
	if !errors.Is(err, ErrSessionBusy) || !errors.As(err, &busy) {
		t.Fatalf("want typed busy error, got %v", err)
	}
	return busy.Status
}
func TestSessionProbeIsReadOnly(t *testing.T) {
	agent, path := sessionFixture(t)
	for _, p := range []string{"", path} {
		v, err := ProbeSession(agent, p)
		if err != nil || v.Busy {
			t.Fatalf("probe: %+v %v", v, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), ".config")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("probe created registry")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("probe created session")
	}
}
func TestSessionRuntimeFilesStayOutsideAgent(t *testing.T) {
	agent, path := sessionFixture(t)
	// Native configuration may be read-only; ownership needs no writable
	// agent directory and must never create runtime files inside it.
	if err := os.Chmod(agent, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(agent, 0700) })
	lease, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	want := filepath.Join(os.Getenv("HOME"), ".config", "mogu", "locks")
	if lease.root != want {
		t.Fatalf("runtime registry %q, want %q", lease.root, want)
	}
	for _, dir := range []string{filepath.Dir(want), want} {
		if st, err := os.Lstat(dir); err != nil || st.Mode().Perm() != 0700 {
			t.Fatalf("%s: %v %v", dir, st, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(os.Getenv("HOME"), ".pi")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("runtime touched ~/.pi: %v", err)
	}
	for _, stage := range []string{"held", "released"} {
		if stage == "released" {
			if err := lease.Close(); err != nil {
				t.Fatal(err)
			}
		}
		status, err := ProbeSession(agent, path)
		if err != nil || status.Busy != (stage == "held") {
			t.Fatalf("%s: unexpected ownership: %+v %v", stage, status, err)
		}
		entries, err := os.ReadDir(agent)
		if err != nil || len(entries) != 0 {
			t.Fatalf("%s: runtime wrote into agent directory: %v %v", stage, entries, err)
		}
	}
}

// The registry is per user, not per state directory: daemons started with
// different MOGU_STATE_DIR values still exclude each other.
func TestSessionRegistryIgnoresStateDir(t *testing.T) {
	agent, path := sessionFixture(t)
	home := os.Getenv("HOME")
	t.Setenv("MOGU_STATE_DIR", filepath.Join(home, "state-a"))
	first, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	t.Setenv("MOGU_STATE_DIR", filepath.Join(home, "state-b"))
	if _, err := AcquireSession(agent, path); !errors.Is(err, ErrSessionBusy) {
		t.Fatalf("second state directory acquired the session: %v", err)
	}
	if status, err := ProbeSession(agent, path); err != nil || !status.Busy {
		t.Fatalf("probe from another state directory: %+v %v", status, err)
	}
	if want := filepath.Join(home, ".config", "mogu", "locks"); first.root != want {
		t.Fatalf("registry %q, want %q", first.root, want)
	}
	for _, dir := range []string{"state-a", "state-b"} {
		if _, err := os.Lstat(filepath.Join(home, dir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("registry used %s: %v", dir, err)
		}
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = second.Close()
}

func TestSessionExclusiveAliasesAndReplacement(t *testing.T) {
	for _, mode := range []string{"existing", "first-persistence", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			agent, path := sessionFixture(t)
			if mode != "first-persistence" {
				if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			lease, err := AcquireSession(agent, path)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			if mode == "first-persistence" {
				if err = os.WriteFile(path, []byte("created"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			alias := filepath.Join(filepath.Dir(path), "hardlink.jsonl")
			if err = os.Link(path, alias); err != nil {
				t.Fatal(err)
			}
			if mode == "replacement" {
				replacement := path + ".tmp"
				if err = os.WriteFile(replacement, []byte("replaced"), 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.Rename(replacement, path); err != nil {
					t.Fatal(err)
				}
			}
			otherAgent := t.TempDir()
			for _, candidate := range []string{path, alias} {
				v := expectSessionBusy(t, otherAgent, candidate)
				if v.OwnerPID != os.Getpid() {
					t.Fatalf("owner %+v", v)
				}
			}
			dirAlias := filepath.Join(t.TempDir(), "directory-alias")
			if err = os.Symlink(filepath.Dir(path), dirAlias); err != nil {
				t.Fatal(err)
			}
			expectSessionBusy(t, agent, filepath.Join(dirAlias, filepath.Base(path)))
			key := lease.key
			lockInfo, err := os.Stat(filepath.Join(lease.root, "locks", key+".lock"))
			if err != nil {
				t.Fatal(err)
			}
			if err = lease.Close(); err != nil {
				t.Fatal(err)
			}
			v, err := ProbeSession(agent, path)
			if err != nil || v.Busy {
				t.Fatalf("clean release: %+v %v", v, err)
			}
			next, err := AcquireSession(otherAgent, path)
			if err != nil {
				t.Fatal(err)
			}
			defer next.Close()
			nextInfo, err := os.Stat(filepath.Join(next.root, "locks", next.key+".lock"))
			if err != nil || !os.SameFile(lockInfo, nextInfo) {
				t.Fatal("release replaced/unlinked stable lock inode")
			}
		})
	}
}
func TestSessionConcurrentAcquireHasOneWinner(t *testing.T) {
	agent, path := sessionFixture(t)
	var wg sync.WaitGroup
	leases := make(chan *SessionLease, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l, e := AcquireSession(agent, path)
			if e == nil {
				leases <- l
			} else if !errors.Is(e, ErrSessionBusy) {
				t.Error(e)
			}
		}()
	}
	wg.Wait()
	close(leases)
	count := 0
	for l := range leases {
		count++
		if err := l.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("writers=%d", count)
	}
}

func TestSessionReservedFirstInodeCoversOldHardlinkAfterReplacement(t *testing.T) {
	agent, path := sessionFixture(t)
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err = l.prepareFile(); err != nil {
		t.Fatal(err)
	}
	alias := path + ".hardlink"
	if err = os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path+".replacement", []byte("new inode"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path+".replacement", path); err != nil {
		t.Fatal(err)
	}
	expectSessionBusy(t, t.TempDir(), alias)
	expectSessionBusy(t, t.TempDir(), path)
}

func TestSessionLockSubstitutionIsRejected(t *testing.T) {
	agent, path := sessionFixture(t)
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	lock := filepath.Join(l.root, "locks", l.key+".lock")
	if err = os.Rename(lock, lock+".old"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if another, err := AcquireSession(agent, path); err == nil {
		another.Close()
		t.Fatal("substituted lock allowed another writer")
	}
	// Restore the original inode so this fixture can release normally.
	if err = os.Rename(lock+".old", lock); err != nil {
		t.Fatal(err)
	}
}

func TestSessionFileAppearingBeforeStartupCannotAliasAnotherWriter(t *testing.T) {
	agent, path := sessionFixture(t)
	a, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	other := path + ".other"
	if err = os.WriteFile(other, []byte("other writer history"), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := AcquireSession(agent, other)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err = os.Link(other, path); err != nil {
		t.Fatal(err)
	}
	if err = a.prepareFile(); err == nil {
		t.Fatal("startup accepted an alias that appeared after acquisition")
	}
	if err = a.abortStart(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(other)
	if err != nil || string(raw) != "other writer history" {
		t.Fatal("failed startup modified another owner's file")
	}
	expectSessionBusy(t, agent, path)
}
func TestSessionRejectsSymlinksAndPrivateRegistryViolations(t *testing.T) {
	agent, path := sessionFixture(t)
	if err := os.WriteFile(path, []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	alias := path + ".symlink"
	if err := os.Symlink(path, alias); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireSession(agent, alias); err == nil {
		t.Fatal("session symlink accepted")
	}
	root, err := sessionRegistry(true)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(filepath.Join(root, "claims"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = AcquireSession(agent, path); err == nil {
		t.Fatal("public registry accepted")
	}
}
func TestSessionUncleanNeverAutoTakesOver(t *testing.T) {
	agent, path := sessionFixture(t)
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.attach(exec.Command("unused")); err != nil {
		t.Fatal(err)
	}
	if err = l.finish(false, "unverified detached writer"); err == nil {
		t.Fatal("uncertain shutdown reported clean")
	}
	v := expectSessionBusy(t, agent, path)
	if !v.Uncertain {
		t.Fatalf("unconfirmed writer became idle: %+v", v)
	}
	if _, err = os.Stat(filepath.Join(l.root, "claims", l.key+".json")); err != nil {
		t.Fatal("unclean record removed")
	}
}

// A busy registry must cost the lease neither its lock nor the reason its
// shutdown was unsafe; the retry records the first verdict, never a cleaner one.
func TestSessionFinishKeepsLockUntilVerdictIsRecorded(t *testing.T) {
	agent, path := sessionFixture(t)
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.attach(exec.Command("unused")); err != nil {
		t.Fatal(err)
	}
	guard, err := registryGuard(l.root)
	if err != nil {
		t.Fatal(err)
	}
	if err = l.finish(false, "unverified detached writer"); err == nil {
		t.Fatal("unrecorded shutdown reported as finished")
	}
	f, err := lockSessionFile(filepath.Join(l.root, "locks", l.key+".lock"), false)
	if f != nil {
		f.Close()
	}
	if !lockContended(err) {
		t.Fatalf("lease released its lock before the verdict was durable: %v", err)
	}
	guard.Close()
	if err = l.finish(true, ""); err == nil {
		t.Fatal("retry upgraded an unsafe shutdown to clean")
	}
	v := expectSessionBusy(t, agent, path)
	if !v.Uncertain || !strings.Contains(v.Reason, "unverified detached writer") {
		t.Fatalf("shutdown reason lost: %+v", v)
	}
}
func TestSessionCloseRetriesAfterBusyRegistry(t *testing.T) {
	agent, path := sessionFixture(t)
	c := leasedClient(t, agent, path, "plain")
	guard, err := registryGuard(c.lease.root)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Close(); err == nil {
		t.Fatal("unrecorded release reported as closed")
	}
	guard.Close()
	// The running instance still holds its lock, so this is ordinary ownership.
	if v := expectSessionBusy(t, agent, path); v.Uncertain || v.OwnerPID != os.Getpid() {
		t.Fatalf("pending release lost its owner: %+v", v)
	}
	if err = c.Close(); err != nil {
		t.Fatalf("clean release was not retried: %v", err)
	}
	next, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = next.Close()
}
func TestSessionFileVanishingBeforeStartupIsNotRecreated(t *testing.T) {
	agent, path := sessionFixture(t)
	if err := os.WriteFile(path, []byte("history"), 0600); err != nil {
		t.Fatal(err)
	}
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	moved := path + ".moved"
	if err = os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err = l.prepareFile(); err == nil {
		t.Fatal("startup recreated a vanished session as an empty one")
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("vanished session path was recreated: %v", err)
	}
	if err = l.abortStart(); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(moved); err != nil || string(raw) != "history" {
		t.Fatal("failed startup modified the moved history")
	}
}

// This fixture is a real process using inherited FD 3 and native JSONL pipes.
// It does not load Pi, a model, credentials, or the network.
func TestLeaseBackendProcess(t *testing.T) {
	mode := os.Getenv("MOGU_LEASE_BACKEND")
	if mode == "" {
		return
	}
	path := ""
	for i, a := range os.Args {
		if a == "--session" && i+1 < len(os.Args) {
			path = os.Args[i+1]
		}
	}
	f := os.NewFile(3, "inherited-session-lock")
	_, fdErr := f.Stat()
	if mode == "drop-lock" {
		f.Close()
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "ready", "pid": os.Getpid(), "file": path, "inherited": fdErr == nil})
	if mode == "orphan" || mode == "drop-lock" {
		for {
			time.Sleep(time.Hour)
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var c map[string]any
		if json.Unmarshal(scanner.Bytes(), &c) != nil {
			os.Exit(3)
		}
		if c["type"] == "create" {
			if os.WriteFile(path, []byte("latest history"), 0600) != nil {
				os.Exit(4)
			}
		}
		_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "response", "id": c["id"], "success": true, "data": map[string]any{"file": path}})
	}
	if mode == "slow-cleanup" {
		time.Sleep(150 * time.Millisecond)
		_ = os.WriteFile(path+".closed", []byte("flushed"), 0600)
	}
	if mode == "tail-cleanup" {
		// Dispose may emit notifications after the UI stops consuming. The
		// transport must drain them until process exit, not close stdout early.
		for i := 0; i < 512; i++ {
			if err := json.NewEncoder(os.Stdout).Encode(map[string]any{"type": "cleanup", "text": strings.Repeat("x", 8192)}); err != nil {
				os.Exit(7)
			}
		}
		_ = os.WriteFile(path+".closed", []byte("flushed"), 0600)
	}
	os.Exit(0)
}
func leasedClient(t *testing.T, agent, path, mode string) *Client {
	t.Helper()
	t.Setenv("MOGU_LEASE_BACKEND", mode)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c, err := Start(Config{Bin: exe, AgentDir: agent, SessionFile: path, Args: []string{"-test.run=^TestLeaseBackendProcess$", "--"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	select {
	case event := <-c.Events():
		var v struct {
			File      string
			Inherited bool
		}
		if json.Unmarshal(event.Data, &v) != nil || v.File != c.SessionFile() || !v.Inherited {
			t.Fatalf("startup identity/lock: %s", event.Data)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no backend ready event")
	}
	return c
}
func TestSessionStartOwnsFixedPathAndCloseWaitsForCleanup(t *testing.T) {
	agent, _ := sessionFixture(t)
	c := leasedClient(t, agent, "", "slow-cleanup")
	path := c.SessionFile()
	if !filepath.IsAbs(path) || !strings.HasPrefix(path, agent+string(filepath.Separator)) {
		t.Fatalf("new path %q", path)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatal("new session inode was not reserved empty before Pi writes")
	}
	expectSessionBusy(t, agent, path)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := c.Call(ctx, map[string]any{"type": "create"}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Call(ctx, map[string]any{"type": "switch_session", "sessionPath": "elsewhere"}); err == nil {
		t.Fatal("backend changed path outside its lease")
	}
	start := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 100*time.Millisecond {
		t.Fatal("Close returned before actual shutdown")
	}
	if _, err := os.Stat(path + ".closed"); err != nil {
		t.Fatal("Close returned before writer cleanup")
	}
	lease, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = lease.Close()
}
func TestSessionStartFailureReleasesReservation(t *testing.T) {
	agent, path := sessionFixture(t)
	if _, err := Start(Config{Bin: filepath.Join(t.TempDir(), "missing-pi"), AgentDir: agent, SessionFile: path}); err == nil {
		t.Fatal("missing executable accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("failed exec left its empty reservation")
	}
	lease, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = lease.Close()
}

func TestSessionCloseDrainsCleanupOutput(t *testing.T) {
	agent, path := sessionFixture(t)
	c := leasedClient(t, agent, path, "tail-cleanup")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".closed"); err != nil {
		t.Fatal("shutdown output was cut off before cleanup")
	}
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
}
func TestSessionForcedCloseStaysUncertain(t *testing.T) {
	agent, path := sessionFixture(t)
	c := leasedClient(t, agent, path, "orphan")
	if err := c.Close(); err == nil {
		t.Fatal("forced writer exit was reported clean")
	}
	v := expectSessionBusy(t, agent, path)
	if !v.Uncertain || !strings.Contains(v.Reason, "forced") {
		t.Fatalf("shutdown diagnosis lost: %+v", v)
	}
}

// A writer starting Pi republishes its claim while other sessions are being
// acquired; their claim scans must never see the replacement mid-check and
// reject the registry as unsafe.
func TestSessionClaimUpdatesDoNotRaceOtherAcquires(t *testing.T) {
	agent, path := sessionFixture(t)
	l, err := AcquireSession(agent, path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			l.mu.Lock()
			err := l.republishLocked()
			l.mu.Unlock()
			if err != nil {
				t.Error(err)
				return
			}
		}
	}()
	dir := filepath.Dir(path)
	deadline := time.Now().Add(5 * time.Second)
	for i := 0; i < 300 && time.Now().Before(deadline); i++ {
		other, err := AcquireSession(agent, filepath.Join(dir, "other-"+strings.Repeat("x", i%7)+".jsonl"))
		// This loop holds the guard almost all the time, which no real
		// writer does; being starved by it is not the failure under test.
		if err != nil && strings.Contains(err.Error(), "session registry is busy") {
			continue
		}
		if err != nil {
			close(stop)
			wg.Wait()
			t.Fatalf("acquire %d: %v", i, err)
		}
		if err = other.Close(); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}
