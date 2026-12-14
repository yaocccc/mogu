package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestInstallGuideCreatesOnlyWhenMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, GuideFile)
	require.NoError(t, installGuide(dir))
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.That(t, len(guide) > 0 && bytes.Equal(b, guide), "guide content differs from template")
	st, err := os.Stat(path)
	require.That(t, err == nil && st.Mode().Perm()&0077 == 0, "guide must not be group or world writable")

	require.NoError(t, os.WriteFile(path, []byte("mine\n"), 0644))
	require.NoError(t, installGuide(dir))
	b, err = os.ReadFile(path)
	require.That(t, err == nil && string(b) == "mine\n", "existing guide was overwritten")
}

func TestInstallGuideDoesNotFollowSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	require.NoError(t, os.Symlink(target, filepath.Join(dir, GuideFile)))
	require.NoError(t, installGuide(dir))
	_, err := os.Lstat(target)
	require.That(t, os.IsNotExist(err), "guide followed a dangling symlink")
}
