package daemon

// A next input can lose its idle slot while the preflight read is in
// progress. Keep the original operation ahead of later inputs. This is only
// safe before any setter or prompt has been attempted.
func (h *handle) requeueBeforeDispatch(j *routeInput, reason string) {
	r := &h.routes
	if !r.preparing(j) {
		return
	}
	if j.op.Intent != "next" || j.op.State != "registered" && j.op.State != "queued" ||
		j.op.OriginID != "" || r.transition.Load() || h.creation != nil || j.member.Key.ID == "" {
		h.routeNotWritten(j, reason)
		return
	}
	if !h.reserveRouteQueue(j) {
		h.routeNotWritten(j, reason) // a known not-written reason clients restore
		return
	}
	if j.op.State == "registered" && h.advance(j, "queued", "", "") != nil {
		// Hold the reservation through a delayed readback. endRoutes also
		// releases it if the daemon stops before the read can complete.
		r.queueBytes += j.bytes
		h.readFailedTransition(j, readRequeue, reason)
		return
	}
	h.restoreQueueHead(j)
	// The timer is only a wakeup. A head can run early or be replaced;
	// another input's timer does not give this one retry eligibility.
	if r.preflightRetry == nil {
		p := &preflightRetry{delay: j.preflightBackoff}
		r.preflightRetry = p
		h.deferPreflightRetry(p)
		j.retry, j.preflightBackoff = preflightRequeued, p.delay
	}
	h.publish()
	j.respond(statusOf(j.op), nil)
}
