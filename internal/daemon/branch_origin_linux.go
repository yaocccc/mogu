package daemon

import "golang.org/x/sys/unix"

// Git appends to the branch reflog on commit. A copied or recreated branch
// can have identical entries, but cannot inherit this file's birth identity.
func (s *Server) branchOrigin(path string) string {
	var st unix.Statx_t
	const mask = unix.STATX_TYPE | unix.STATX_INO | unix.STATX_BTIME | unix.STATX_NLINK
	if unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, mask, &st) != nil ||
		st.Mask&mask != mask || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Btime.Sec == 0 {
		return ""
	}
	return s.worktreeDigest(st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec)
}
