//go:build unix

package agy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy/store"
	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/backend/procutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// Unlike acp, clean has no storage flags. Pin the executable and canonical
// HOME; never inherit storage overrides, project cwd, or acp arguments.
type cleanCommand struct {
	bin, home string
	info      os.FileInfo
}

func (d *Driver) cleanCommand(k driver.NativeKey) (cleanCommand, bool) {
	sc := d.store.Scope()
	home := filepath.Dir(filepath.Dir(sc.Root()))
	if !sc.OwnsDeletionKey(k) || home == "/" || filepath.Join(home, ".gemini", "antigravity-cli") != sc.Root() {
		return cleanCommand{}, false
	}
	bin := d.bin
	if !filepath.IsAbs(bin) {
		var err error
		bin, err = exec.LookPath(bin)
		if err != nil || !filepath.IsAbs(bin) {
			return cleanCommand{}, false
		}
	}
	info, err := fsutil.CheckRegularOwned(bin)
	if err != nil || filepath.Clean(bin) != bin || info.Mode().Perm()&0022 != 0 || info.Mode().Perm()&0111 == 0 {
		return cleanCommand{}, false
	}
	return cleanCommand{bin: bin, home: home, info: info}, true
}

func (d *Driver) OwnsDeletionKey(k driver.NativeKey) bool {
	_, ok := d.cleanCommand(k)
	return ok
}

// Revalidate the selected executable and HOME at mutation time, not on
// every list row and live update. DeletionTarget verifies the storage root.
func (c cleanCommand) trusted() bool {
	if _, _, err := fsutil.CheckTrustedRoot(filepath.Dir(c.bin), false); err != nil {
		return false
	}
	info, err := fsutil.CheckRegularOwned(c.bin)
	return err == nil && session.SameFileVersion(c.info, info) && c.info.Mode() == info.Mode() &&
		fsutil.CheckDirOwned(c.home) == nil && fsutil.CheckDirOwned(filepath.Join(c.home, ".gemini")) == nil
}

func (c cleanCommand) run(ctx context.Context, sc store.Scope, k driver.NativeKey, target os.FileInfo) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.bin, "conversations", "clean", "--yes", k.ID)
	cmd.Env = []string{"HOME=" + c.home, "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	cmd.Dir = c.home
	// Drain arbitrary titles and tables without treating their format as a
	// success signal. Only recognize specific failures on bounded output.
	stdout, stderr := &limitedBuffer{max: 64 << 10}, &limitedBuffer{max: 1024}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	err := procutil.RunGroup(cmd, time.Second)
	if cmd.Process == nil {
		if errors.Is(err, procutil.ErrUnsupported) {
			return driver.ErrDeleteUnsupported
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return driver.ErrUnavailable
	}
	after, checkErr := sc.DeletionTarget(k)
	if ctx.Err() != nil || checkErr != nil || errors.Is(err, procutil.ErrCleanup) {
		return driver.ErrDeliveryUnknown
	}
	if err == nil && after == nil {
		return nil
	}
	// A failed clean can already have removed the DB (e.g. a locked index).
	// Never forward raw CLI diagnostics, even when the target is unchanged.
	if after == nil || !session.SameFileVersion(target, after) || cmd.ProcessState.ExitCode() != 1 || stdout.overflow || stderr.overflow {
		return driver.ErrDeliveryUnknown
	}
	out, diag := stdout.buf.String(), stderr.buf.String()
	if out == "" && diag == "Error: conversation \""+k.ID+"\" not found\n" {
		return errors.New("agy conversation not found")
	}
	denied := "Deleted 0 conversation(s), reclaimed 0 B.\nWarning: delete " + k.ID + ": remove " + sc.ConversationPath(k.ID) + ": permission denied\n"
	if diag == "Error: 1 error(s) occurred during delete\n" && strings.HasSuffix(out, denied) {
		return errors.New("agy conversation deletion failed: permission denied")
	}
	return driver.ErrDeliveryUnknown
}

func (d *Driver) WithDeletion(ctx context.Context, k driver.NativeKey, _ string, mode driver.DeletionMode, run driver.RunDeletion) error {
	return d.withDeletion(ctx, k, mode, nil, false, run)
}

func (d *Driver) DeletionSelection(k driver.NativeKey) os.FileInfo {
	info, _ := d.store.Scope().DeletionTarget(k)
	return info
}

// GroupDeletionSelection binds the confirmation digest and the later guarded
// mutation to one stat. Only a verified absence may yield an empty identity.
func (d *Driver) GroupDeletionSelection(k driver.NativeKey) (os.FileInfo, string, error) {
	info, err := d.store.Scope().DeletionTarget(k)
	if err != nil || info == nil {
		return nil, "", err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return nil, "", store.ErrOwnership
	}
	return info, fmt.Sprintf("%d:%d:%d:%d", st.Dev, st.Ino, info.Size(), info.ModTime().UnixNano()), nil
}

func (d *Driver) WithSelectedDeletion(ctx context.Context, k driver.NativeKey, _ string, mode driver.DeletionMode, selected os.FileInfo, run driver.RunDeletion) error {
	return d.withDeletion(ctx, k, mode, selected, true, run)
}

func sameOrGrown(selected, current os.FileInfo) bool {
	return selected != nil && current != nil && os.SameFile(selected, current) && current.Size() >= selected.Size()
}

// A nil selection from a handle or group never authorizes an appeared file.
func (d *Driver) withDeletion(ctx context.Context, k driver.NativeKey, mode driver.DeletionMode, selected os.FileInfo, requireSelection bool, run driver.RunDeletion) error {
	command, ok := d.cleanCommand(k)
	if !ok || mode > driver.ConfirmMissingOnly {
		return driver.ErrDeleteUnsupported
	}
	if err := d.acquireWriter(k.ID); err != nil {
		return err
	}
	defer d.releaseWriter(k.ID)
	if err := ctx.Err(); err != nil {
		return err
	}
	sc := d.store.Scope()
	before, err := sc.DeletionTarget(k)
	if err != nil {
		return err
	}
	if before == nil {
		if mode == driver.DeleteExisting {
			return store.ErrOwnership
		}
	} else if mode == driver.ConfirmMissingOnly || requireSelection && !sameOrGrown(selected, before) {
		return store.ErrOwnership
	}

	// run calls remove synchronously, then commits under the same writer slot.
	allowed, cleaned := true, false
	err = run(func() error {
		if !allowed {
			return driver.ErrDeleteUnsupported
		}
		allowed = false
		if err := ctx.Err(); err != nil {
			return err
		}
		if !command.trusted() {
			return store.ErrOwnership
		}
		defer d.titles.Forget(k)
		defer d.store.ForgetVerified(k.ID)
		if before == nil {
			return sc.ConfirmMissing(ctx, k) // Never turn a missing confirmation into a clean.
		}
		current, err := sc.DeletionTarget(k)
		if err != nil || !sameOrGrown(before, current) {
			return store.ErrOwnership
		}
		err = command.run(ctx, sc, k, current)
		cleaned = err == nil
		return err
	}, before == nil)
	if allowed { // No removal requested: invalidate any retained callback.
		allowed = false
		if err == nil {
			return driver.ErrDeleteUnsupported
		}
	}
	if errors.Is(err, driver.ErrDeliveryUnknown) || cleaned && err != nil {
		d.fenceWriter(k.ID)
		return driver.ErrDeliveryUnknown
	}
	return err
}
