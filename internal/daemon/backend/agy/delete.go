//go:build unix

package agy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync/atomic"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Unlike acp, clean has no storage flags. Only expose it for a trusted
// executable and a canonical HOME layout. Never inherit storage overrides,
// credentials, project cwd, or acp startup arguments.
type cleanCommand struct {
	bin, home string
	info      os.FileInfo
}

func (d *Driver) cleanCommand(k driver.NativeKey) (cleanCommand, bool) {
	sc := d.store.Scope()
	gemini := filepath.Dir(sc.Root())
	home := filepath.Dir(gemini)
	if !sc.OwnsDeletionKey(k) || home == "/" || filepath.Join(home, ".gemini", "antigravity-cli") != sc.Root() ||
		fsutil.CheckDirOwned(home) != nil || fsutil.CheckDirOwned(gemini) != nil || fsutil.CheckDirOwned(sc.Root()) != nil {
		return cleanCommand{}, false
	}
	bin, err := exec.LookPath(d.bin)
	if err != nil || !filepath.IsAbs(bin) || filepath.Clean(bin) != bin {
		return cleanCommand{}, false
	}
	if _, _, err := fsutil.CheckTrustedRoot(filepath.Dir(bin), false); err != nil {
		return cleanCommand{}, false
	}
	info, err := fsutil.CheckRegularOwned(bin)
	if err != nil || info.Mode().Perm()&0022 != 0 {
		return cleanCommand{}, false
	}
	return cleanCommand{bin: bin, home: home, info: info}, true
}

func (d *Driver) OwnsDeletionKey(k driver.NativeKey) bool {
	_, ok := d.cleanCommand(k)
	return ok
}

// agy 1.6.4 reports a total, not separate main/subagent counts. The title is
// untrusted: never search it for an ID, a count or a success indication.
const cleanSize = `[0-9]+(?:\.[0-9]+)?[ \t]+[KMGT]?B`

var singletonPreview = regexp.MustCompile(`\AMatched 1 conversation\(s\) to delete \(` + cleanSize + ` on disk\):
[ \t]*ID[ \t]+SIZE[ \t]+MODIFIED[ \t]+ROLE[ \t]+TITLE[ \t]*
[ \t]*([0-9a-f-]+)[ \t]+` + cleanSize + `[ \t]+[0-9]{4}-[0-9]{2}-[0-9]{2}[ \t]+main[ \t]+[^\r\n\x00\x1b]*

Dry run only; no changes made\.\n?\z`)

func (c cleanCommand) run(ctx context.Context, id string, preview bool) error {
	flag := "--yes"
	if preview {
		flag = "--dry-run"
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Flags MUST precede the positional ID: a trailing dry-run can be ignored.
	cmd := exec.CommandContext(ctx, c.bin, "conversations", "clean", flag, id)
	cmd.Env = []string{"HOME=" + c.home, "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	cmd.Dir = c.home
	if procutil.SetGroupCancel(cmd, time.Second) != nil {
		return driver.ErrDeleteUnsupported
	}
	stdout := &limitedBuffer{max: 64 << 10, onOverflow: cancel}
	stderr := &limitedBuffer{} // detect unexpected diagnostics without retaining them
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil || ctx.Err() != nil || stdout.overflow || stderr.overflow {
		if !preview && cmd.Process != nil {
			return driver.ErrDeliveryUnknown
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return driver.ErrUnavailable
	}
	if preview {
		match := singletonPreview.FindSubmatch(stdout.buf.Bytes())
		if match == nil || string(match[1]) != id {
			return driver.ErrDeleteUnsupported
		}
	}
	return nil
}

func (d *Driver) WithDeletion(ctx context.Context, k driver.NativeKey, cwd string, mode driver.DeletionMode, run func(func() error) error) error {
	return d.WithSelectedDeletion(ctx, k, cwd, mode, d.DeletionSelection(k), run)
}

func (d *Driver) DeletionSelection(k driver.NativeKey) os.FileInfo {
	return d.store.Scope().DeletionSelection(k)
}

func (d *Driver) WithSelectedDeletion(ctx context.Context, k driver.NativeKey, cwd string, mode driver.DeletionMode, selected os.FileInfo, run func(func() error) error) error {
	command, ok := d.cleanCommand(k)
	if !ok || mode > driver.ConfirmMissingOnly {
		return driver.ErrDeleteUnsupported
	}
	guard, err := d.store.BeginDeletion(k.ID)
	if err != nil {
		return err
	}
	defer guard.End()
	preview, err := guard.PreviewSidecars()
	if err != nil {
		return err
	}
	before, err := guard.Inspect(ctx, k, cwd, preview)
	if err != nil {
		return err
	}
	missing := before.Missing(k.ID)
	if missing && mode == driver.DeleteExisting || !missing && mode == driver.ConfirmMissingOnly {
		return store.ErrOwnership
	}
	if !missing {
		if !before.Selected(k.ID, selected) {
			return store.ErrOwnership
		}
		if err := command.run(ctx, k.ID, true); err != nil {
			return err
		}
		next, err := guard.PreviewSidecars()
		if err != nil {
			return err
		}
		if !preview.AllowsPreview(next) {
			return store.ErrOwnership
		}
		preview = next
	}
	var used atomic.Bool
	defer used.Store(true)
	return run(func() error {
		if used.Swap(true) {
			return driver.ErrDeleteUnsupported
		}
		current, err := guard.Inspect(ctx, k, cwd, preview)
		if err != nil {
			return err
		}
		if !before.Matches(current, "") {
			return store.ErrOwnership
		}
		if missing {
			d.titles.Forget(k)
			guard.Forget(k.ID)
			return nil // Never switch to deletion on reappearance.
		}
		next, ok := d.cleanCommand(k)
		if !ok || next.bin != command.bin || !session.SameFileVersion(command.info, next.info) {
			return store.ErrOwnership
		}
		d.titles.Forget(k)
		guard.Forget(k.ID)
		err = command.run(ctx, k.ID, false)
		if err == nil {
			after, checkErr := guard.Inspect(ctx, k, cwd, store.PreviewSidecars{})
			if checkErr != nil || !before.Matches(after, k.ID) {
				err = driver.ErrDeliveryUnknown
			}
		}
		// A failed command may already have removed files. Do not let a
		// retry or resume run against an indeterminate native state.
		if err == driver.ErrDeliveryUnknown {
			d.fenceWriter(k.ID)
		}
		return err
	})
}
