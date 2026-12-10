package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
)

// Paired devices live outside the daemon's state directory, in the host
// user's ~/.config/mogud/pairing/<instance>/paired-devices.json. The
// instance ID is derived from the absolute state directory, so each daemon
// instance has its own list and never reads or changes another's. Every
// level below ~/.config must be a private real directory (0700, owned by
// this user, not a symlink); anything else stops the daemon (fail closed).

var errUnsafePairingDir = errors.New("unsafe paired devices directory (require private directories owned by this user, not symlinks)")

// pairingInstanceID is the stable directory name for a state directory.
func pairingInstanceID(stateDir string) (string, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:])[:32], nil
}

// pairingDevicesPath returns the devices file for stateDir, creating the
// private directories it needs and checking every existing one.
func pairingDevicesPath(stateDir string) (string, error) {
	id, err := pairingInstanceID(stateDir)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return "", errors.New("cannot resolve the home directory for paired devices")
	}
	config := filepath.Join(home, ".config")
	// ~/.config itself may be a symlink (dotfile managers); it must still be
	// a directory of this user that others cannot write.
	if err := os.Mkdir(config, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	st, err := os.Stat(config)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || !ownedByUser(st) || st.Mode().Perm()&0o022 != 0 {
		return "", errUnsafePairingDir
	}
	dir := config
	for _, name := range []string{proto.PairingConfigDir, proto.PairingDevicesDir, id} {
		dir = filepath.Join(dir, name)
		if err := privateDir(dir); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, proto.DevicesFile), nil
}

// privateDir creates dir with 0700 or checks that an existing one is a
// private real directory of this user.
func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 || !ownedByUser(st) || st.Mode().Perm()&0o077 != 0 {
		return errUnsafePairingDir
	}
	return nil
}
