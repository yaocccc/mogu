//go:build !linux && !darwin

package daemon

// Without stable birth metadata, keep the branch.
func (s *Server) branchOrigin(path string) string { return "" }
