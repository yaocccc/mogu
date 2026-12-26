//go:build unix

package fsutil

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/require"
)

func TestTrustedRootWalksAndOwnedFiles(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	require.NoError(t, os.Chmod(base, 0o700))

	// Existing root + owner symlink alias resolve to the same canonical path.
	realDir, alias := filepath.Join(base, "store"), filepath.Join(base, "alias")
	require.NoError(t, os.Mkdir(realDir, 0o700))
	require.NoError(t, os.Symlink(realDir, alias))
	got, err := ResolveTrustedPath(alias, false)
	require.That(t, err == nil && got == realDir, got, err)
	info, ident, err := CheckTrustedRoot(got, false)
	require.That(t, err == nil && info != nil && ident != "", info, ident, err)

	// Missing suffix: rejected when allowMissing=false, accepted when allowMissing=true; ".." rejected.
	future := filepath.Join(base, "not-yet", "leaf")
	_, err = ResolveTrustedPath(future, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	gotFuture, err := ResolveTrustedPath(future, true)
	require.That(t, err == nil && gotFuture == future, gotFuture, err)
	fi, id, err := CheckTrustedRoot(gotFuture, true)
	require.That(t, err == nil && fi == nil && id == "", fi, id, err)
	_, err = ResolveTrustedPath(base+"/not-yet/../store", true)
	require.That(t, errors.Is(err, ErrUntrusted), err)

	// Group/world-writable directory rejected by all checks.
	unsafeDir := filepath.Join(base, "unsafe")
	require.NoError(t, os.Mkdir(unsafeDir, 0o700))
	require.NoError(t, os.Chmod(unsafeDir, 0o777))
	_, err = ResolveTrustedPath(unsafeDir, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	_, _, err = CheckTrustedRoot(unsafeDir, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	require.That(t, errors.Is(CheckDirOwned(unsafeDir), ErrUntrusted))

	// CheckRegularOwned and ReadRootFile with RequireOwned; symlinks rejected; missing preserves ErrNotExist.
	filePath, linkPath := filepath.Join(realDir, "settings.json"), filepath.Join(realDir, "link.json")
	require.NoError(t, os.WriteFile(filePath, []byte(`{"ok":true}`), 0o600))
	_, err = CheckRegularOwned(filePath)
	require.NoError(t, err)
	raw, _, err := ReadRootFile(realDir, "settings.json", 1024, RequireOwned)
	require.That(t, err == nil && string(raw) == `{"ok":true}`, string(raw), err)

	require.NoError(t, os.Symlink(filePath, linkPath))
	_, err = CheckRegularOwned(linkPath)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	_, _, err = ReadRootFile(realDir, "link.json", 1024, RequireOwned)
	require.That(t, err != nil, "ReadRootFile followed symlink")

	absent := filepath.Join(realDir, "absent")
	require.That(t, errors.Is(CheckDirOwned(absent), os.ErrNotExist))
	_, err = CheckRegularOwned(absent)
	require.That(t, errors.Is(err, os.ErrNotExist), err)
}
