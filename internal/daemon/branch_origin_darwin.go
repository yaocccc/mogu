package daemon

import "golang.org/x/sys/unix"

func (s *Server) branchOrigin(path string) string {
	var st unix.Stat_t
	if unix.Lstat(path, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Btim.Sec == 0 {
		return ""
	}
	return s.worktreeDigest(st.Dev, st.Ino, st.Btim.Sec, st.Btim.Nsec)
}
