package daemon

// A next input can lose its idle slot while the preflight read is in
// progress. Keep the original operation ahead of later inputs. This is only
// safe before any setter or prompt has been attempted.
func (h *handle) requeuePiRoute(j *routeInput, reason string) {
	r := &h.routes
	if j.op.Intent != "next" || j.op.State != "registered" && j.op.State != "queued" ||
		j.redirected || j.op.OriginID != "" || r.transition.Load() || h.creation != nil || j.member.Key.ID == "" {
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
		h.readFailedTransition(j, "queued", reason)
		return
	}
	h.restoreQueueHead(j)
	if r.piSettlement == nil {
		p := &piSettlement{delay: j.piBackoff}
		r.piSettlement = p
		h.deferPiSettlement(p)
		j.piBackoff = p.delay
	}
	h.publish()
	j.respond(statusOf(j.op), nil)
}
