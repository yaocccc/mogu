package daemon

// Observe the backoff between native idle probes, without suppressing a probe
// or altering its verdict. Cancelling the process mid-RPC-write would test
// uncertain process shutdown rather than cold readback.
func PiProbeRefused(s *Server, id string) bool {
	h := s.recoveryHandle(id)
	if h == nil {
		return false
	}
	result := make(chan bool, 1)
	if !h.post(func() {
		p := h.routes.settle
		result <- p != nil && p.probe == probeBackoff && p.retry != nil && !h.routes.awaitingReceipt() && p.w == h.routes.writer && p.epoch == h.routes.epoch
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
