package daemon

// Observe the backoff between native idle probes, without suppressing a probe
// or altering its verdict. Cancelling the process mid-RPC-write would test
// uncertain process shutdown, which must retain its lease, not cold readback.
func PiProbeRefused(s *Server, id string) bool {
	h := s.recoveryHandle(id)
	if h == nil {
		return false
	}
	result := make(chan bool, 1)
	if !h.post(func() {
		p := h.routes.piSettlement
		result <- p != nil && !p.probing && !p.waitingLocal && h.routes.piRetry != nil && h.refreshing == 0 && h.inflight == 0
	}) {
		return false
	}
	select {
	case got := <-result:
		return got
	case <-h.done:
		return false
	}
}
