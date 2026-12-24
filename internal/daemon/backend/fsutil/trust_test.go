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
	base := t.TempDir()
	require.NoError(t, os.Chmod(base, 0o700))

	// Existing root + owner symlink alias resolve to the same canonical path.
	realDir := filepath.Join(base, "store")
	require.NoError(t, os.Mkdir(realDir, 0o700))
	alias := filepath.Join(base, "alias")
	require.NoError(t, os.Symlink(realDir, alias))

	got, err := ResolveTrustedPath(alias, false)
	require.NoError(t, err)
	require.That(t, got == realDir, got, realDir)

	info, ident, err := CheckTrustedRoot(got, false)
	require.NoError(t, err)
	require.That(t, info != nil && ident != "", info, ident)

	// Not-yet-created suffix rejected when allowMissing=false, accepted when allowMissing=true.
	future := filepath.Join(base, "not-yet", "leaf")
	_, err = ResolveTrustedPath(future, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)

	gotFuture, err := ResolveTrustedPath(future, true)
	require.NoError(t, err)
	require.That(t, gotFuture == future, gotFuture, future)

	fi, id, err := CheckTrustedRoot(gotFuture, true)
	require.NoError(t, err)
	require.That(t, fi == nil && id == "", fi, id)

	// ".." after missing segment must be rejected (avoid filepath.Join which cleans "..").
	_, err = ResolveTrustedPath(base+"/not-yet/../store", true)
	require.That(t, errors.Is(err, ErrUntrusted), err)

	// Group/world-writable leaf or ancestor must be rejected.
	unsafeDir := filepath.Join(base, "unsafe")
	require.NoError(t, os.Mkdir(unsafeDir, 0o700))
	require.NoError(t, os.Chmod(unsafeDir, 0o777))
	_, err = ResolveTrustedPath(unsafeDir, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	_, _, err = CheckTrustedRoot(unsafeDir, false)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	require.That(t, errors.Is(CheckDirOwned(unsafeDir), ErrUntrusted))

	// CheckRegularOwned and ReadRootFile with RequireOwned.
	filePath := filepath.Join(realDir, "settings.json")
	require.NoError(t, os.WriteFile(filePath, []byte(`{"ok":true}`), 0o600))
	_, err = CheckRegularOwned(filePath)
	require.NoError(t, err)
	raw, _, err := ReadRootFile(realDir, "settings.json", 1024, RequireOwned)
	require.NoError(t, err)
	require.That(t, string(raw) == `{"ok":true}`, string(raw))

	// Symlink file rejected by CheckRegularOwned and ReadRootFile.
	linkPath := filepath.Join(realDir, "link.json")
	require.NoError(t, os.Symlink(filePath, linkPath))
	_, err = CheckRegularOwned(linkPath)
	require.That(t, errors.Is(err, ErrUntrusted), err)
	_, _, err = ReadRootFile(realDir, "link.json", 1024, RequireOwned)
	require.That(t, err != nil, "ReadRootFile followed symlink")

	// Missing paths preserve os.ErrNotExist.
	require.That(t, errors.Is(CheckDirOwned(filepath.Join(realDir, "absent")), os.ErrNotExist))
	_, err = CheckRegularOwned(filepath.Join(realDir, "absent"))
	require.That(t, errors.Is(err, os.ErrNotExist), err)
}
