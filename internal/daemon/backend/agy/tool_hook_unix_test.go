//go:build unix

package agy_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/yaocccc/mogu/internal/require"
)

func TestToolHookRestrictiveUmask(t *testing.T) {
	d, path := hookFixture(t)
	defer syscall.Umask(syscall.Umask(0477))
	changed, err := d.SetToolHook(true)
	require.NoError(t, err)
	require.That(t, changed && d.ToolHookEnabled(), d.ToolHookStatus())
	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	require.That(t, dir.Mode().Perm() == 0700, dir.Mode())
	changed, err = d.SetToolHook(false)
	require.NoError(t, err)
	backups, err := filepath.Glob(path + ".mogu-*.bak")
	require.NoError(t, err)
	require.That(t, changed && len(backups) == 1, changed, backups)
	for _, file := range []string{path, backups[0]} {
		info, err := os.Stat(file)
		require.NoError(t, err)
		require.That(t, info.Mode().Perm() == 0600, file, info.Mode())
	}
	s := d.ToolHookStatus()
	require.That(t, !s.Installed && s.Problem == "", s)
}

func TestToolHookReplacedDirectory(t *testing.T) {
	d, path := hookFixture(t)
	dir := filepath.Dir(path)
	require.NoError(t, os.MkdirAll(dir, 0700))
	lock, err := os.Open(dir)
	require.NoError(t, err)
	defer lock.Close()
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX))
	synctest.Test(t, func(t *testing.T) {
		var changed bool
		var writeErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			changed, writeErr = d.SetToolHook(true)
		}()
		synctest.Wait() // the installer has opened the directory and is waiting for our lock
		require.NoError(t, os.Rename(dir, dir+".old"))
		require.NoError(t, os.Mkdir(dir, 0700))
		require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_UN))
		<-done
		require.That(t, !changed && writeErr != nil, changed, writeErr)
		for _, p := range []string{dir, dir + ".old"} {
			files, err := os.ReadDir(p)
			require.NoError(t, err)
			require.That(t, len(files) == 0, files)
		}
	})
}
