package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Paired devices live in the daemon's private state directory, in
// paired-devices.json (mode 0600), so each daemon instance has its own list.
// The state directory must be a real directory of this user that others
// cannot write (mogud itself requires 0700); anything unsafe stops the daemon
// (fail closed).
//
// Earlier versions kept the list in the host user's
// ~/.config/mogud/pairing/<instance>/paired-devices.json, where <instance>
// is derived from the absolute state directory. A daemon whose state
// directory has no devices file moves that file in once: it is checked,
// written atomically to the new place and only then removed. A legacy file
// that is unsafe or malformed stops the daemon instead of losing devices.

var errUnsafePairingDir = errors.New("unsafe paired devices directory (require private directories owned by this user, not symlinks)")

const devicesFileLimit = 1 << 20

type pairedDevicesFile struct {
	Devices []deviceRecord `json:"devices"`
}

// save writes the device list atomically with mode 0600. Called under mu.
func (p *pairing) save(devices []deviceRecord) error {
	if p.path == "" {
		return nil
	}
	if devices == nil {
		devices = []deviceRecord{}
	}
	w := statefile.WriteOptions{Pattern: ".devices-*.tmp", ExactMode: true, Sync: true}
	return w.WriteJSON(p.path, devicesFileLimit, pairedDevicesFile{devices})
}

// pairingInstanceID is the legacy directory name for a state directory.
func pairingInstanceID(stateDir string) (string, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(filepath.Clean(abs)))
	return hex.EncodeToString(sum[:])[:32], nil
}

// pairingDevicesPath returns the devices file in stateDir, creating the
// directory (0700) if needed and checking that it is a real directory of
// this user that others cannot write.
func pairingDevicesPath(stateDir string) (string, error) {
	abs, err := filepath.Abs(stateDir)
	if err != nil {
		return "", err
	}
	if err := os.Mkdir(abs, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 || !ownedByUser(st) || st.Mode().Perm()&0o022 != 0 {
		return "", errors.New("unsafe state directory for paired devices (require a directory owned by this user that others cannot write, not a symlink)")
	}
	return filepath.Join(abs, proto.DevicesFile), nil
}

// legacyDevicesPath returns the pre-state-directory devices file of
// stateDir, or "" when there is none. Nothing is created. When the file
// exists, every directory above it must be safe: ~/.config a directory of
// this user that others cannot write, the levels below private real
// directories.
func legacyDevicesPath(stateDir string) (string, error) {
	id, err := pairingInstanceID(stateDir)
	if err != nil {
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" || !filepath.IsAbs(home) {
		return "", nil
	}
	config := filepath.Join(home, ".config")
	dirs := []string{filepath.Join(config, proto.PairingConfigDir)}
	dirs = append(dirs, filepath.Join(dirs[0], proto.PairingDevicesDir))
	dirs = append(dirs, filepath.Join(dirs[1], id))
	path := filepath.Join(dirs[2], proto.DevicesFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return "", nil
	} else if err != nil {
		return "", err
	}
	// ~/.config itself may be a symlink (dotfile managers).
	st, err := os.Stat(config)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || !ownedByUser(st) || st.Mode().Perm()&0o022 != 0 {
		return "", errUnsafePairingDir
	}
	for _, dir := range dirs {
		st, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !st.IsDir() || st.Mode()&fs.ModeSymlink != 0 || !ownedByUser(st) || st.Mode().Perm()&0o077 != 0 {
			return "", errUnsafePairingDir
		}
	}
	return path, nil
}

// readDevices loads a devices file; found is false when it does not exist.
// It must be a private regular file of this user with well-formed records.
func readDevices(path string) (devices []deviceRecord, found bool, err error) {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if !st.Mode().IsRegular() || !ownedByUser(st) || st.Mode().Perm()&0o077 != 0 || st.Size() > devicesFileLimit {
		return nil, false, errors.New("unsafe paired devices file (require a private regular file)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false, err
	}
	var file pairedDevicesFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, false, errors.New("malformed paired devices file")
	}
	for _, d := range file.Devices {
		if b, err := hex.DecodeString(d.Hash); err != nil || len(b) != sha256.Size || d.ID == "" {
			return nil, false, errors.New("malformed paired devices file")
		}
	}
	return file.Devices, true, nil
}

// loadDevices reads the devices of stateDir into p, moving a legacy file
// into the state directory first if there is no file there yet.
func (p *pairing) loadDevices(stateDir string) error {
	devices, found, err := readDevices(p.path)
	if err != nil {
		return err
	}
	if !found {
		legacy, err := legacyDevicesPath(stateDir)
		if err != nil {
			return fmt.Errorf("legacy paired devices (~/.config/%s): %w", proto.PairingConfigDir, err)
		}
		if legacy != "" {
			if devices, _, err = readDevices(legacy); err != nil {
				return fmt.Errorf("legacy paired devices %s: %w", legacy, err)
			}
			if err = p.save(devices); err != nil {
				return fmt.Errorf("move paired devices into the state directory: %w", err)
			}
			removeLegacyDevices(legacy)
		}
	}
	p.devices = devices
	return nil
}

// removeLegacyDevices deletes a migrated legacy file and, if they are now
// empty, its instance, pairing and mogud directories. Failures are ignored:
// the state directory's file is authoritative from now on.
func removeLegacyDevices(path string) {
	if os.Remove(path) != nil {
		return
	}
	dir := filepath.Dir(path)
	for range 3 {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}
