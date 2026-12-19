package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/statefile"
)

// Paired devices live in the daemon's private state directory, in
// paired-devices.json (mode 0600), so each daemon instance has its own list.
// The state directory must be a real directory of this user that others
// cannot write (mogud itself requires 0700); anything unsafe stops the daemon
// (fail closed).
const devicesFileLimit = 1 << 20

type pairedDevicesFile struct {
	Devices []deviceRecord `json:"devices"`
}

// save writes the device list atomically with mode 0600. Called under mu.
func (p *pairing) save(devices []deviceRecord) error {
	if p.path == "" {
		return nil
	}
	w := statefile.WriteOptions{Pattern: ".devices-*.tmp", ExactMode: true, Sync: true}
	return w.WriteJSON(p.path, devicesFileLimit, pairedDevicesFile{nonNilJSONSlice(devices)})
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

// readDevices loads a private regular file of this user, if present.
func readDevices(path string) ([]deviceRecord, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || !ownedByUser(st) || st.Mode().Perm()&0o077 != 0 || st.Size() > devicesFileLimit {
		return nil, errors.New("unsafe paired devices file (require a private regular file)")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file pairedDevicesFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, errors.New("malformed paired devices file")
	}
	for _, d := range file.Devices {
		if b, err := hex.DecodeString(d.Hash); err != nil || len(b) != sha256.Size || d.ID == "" {
			return nil, errors.New("malformed paired devices file")
		}
	}
	return file.Devices, nil
}
