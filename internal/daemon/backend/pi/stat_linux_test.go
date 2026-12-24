//go:build linux

package pi

import (
	"io/fs"
	"syscall"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/require"
)

type fakeStatInfo struct{ st syscall.Stat_t }

func (f fakeStatInfo) Name() string       { return "fake" }
func (f fakeStatInfo) Size() int64        { return f.st.Size }
func (f fakeStatInfo) Mode() fs.FileMode  { return fs.FileMode(f.st.Mode) }
func (f fakeStatInfo) ModTime() time.Time { return time.Unix(f.st.Mtim.Sec, f.st.Mtim.Nsec) }
func (f fakeStatInfo) IsDir() bool        { return false }
func (f fakeStatInfo) Sys() any           { return &f.st }

func TestSameFileMetadataExcludesAtim(t *testing.T) {
	base := syscall.Stat_t{
		Dev: 1, Ino: 2, Nlink: 1, Mode: 0100600, Uid: 1000, Gid: 1000,
		Size: 128, Blocks: 8,
		Atim: syscall.Timespec{Sec: 100, Nsec: 1},
		Mtim: syscall.Timespec{Sec: 200, Nsec: 2},
		Ctim: syscall.Timespec{Sec: 300, Nsec: 3},
	}
	sameExceptAtim := base
	sameExceptAtim.Atim = syscall.Timespec{Sec: 999, Nsec: 999}
	require.That(t, sameFileMetadata(fakeStatInfo{base}, fakeStatInfo{sameExceptAtim}), "Atim-only change invalidated cache")

	for name, mutate := range map[string]func(*syscall.Stat_t){
		"dev":    func(s *syscall.Stat_t) { s.Dev++ },
		"ino":    func(s *syscall.Stat_t) { s.Ino++ },
		"nlink":  func(s *syscall.Stat_t) { s.Nlink++ },
		"mode":   func(s *syscall.Stat_t) { s.Mode = 0100640 },
		"uid":    func(s *syscall.Stat_t) { s.Uid++ },
		"gid":    func(s *syscall.Stat_t) { s.Gid++ },
		"size":   func(s *syscall.Stat_t) { s.Size++ },
		"blocks": func(s *syscall.Stat_t) { s.Blocks++ },
		"mtim":   func(s *syscall.Stat_t) { s.Mtim.Nsec++ },
		"ctim":   func(s *syscall.Stat_t) { s.Ctim.Nsec++ },
	} {
		t.Run(name, func(t *testing.T) {
			changed := base
			mutate(&changed)
			require.That(t, !sameFileMetadata(fakeStatInfo{base}, fakeStatInfo{changed}), "missed metadata change", name)
		})
	}
}
