package catalog

import "context"

// Select by the open segment, never discovery order or the selected route.
// Older single-member operations need no target mapping. For a handoff,
// require its verified target, start boundary, and the operation's own segment
// anchor or original transfer receipt. Use this predicate both before native
// I/O and inside the commit transaction.
const eligibleSegmentTurn = `EXISTS(
	SELECT 1 FROM segments g WHERE g.logical_id=operations.logical_id AND g.state='open' AND g.segment_id=?
	AND ((g.ordinal=0 AND (SELECT count(*) FROM native_sessions n WHERE n.logical_id=g.logical_id)=1)
	OR (g.ordinal>0 AND EXISTS(SELECT 1 FROM transfers t WHERE t.logical_id=g.logical_id AND t.result='verified'
		AND t.target_native=g.native_key AND json_extract(t.dedup_map,'$.TargetSegment')=g.segment_id
		AND json_extract(t.dedup_map,'$.TargetStart.Cursor')=g.after_cursor AND json_extract(t.dedup_map,'$.TargetStart.Branch')=g.branch
		AND ((t.operation_id=operations.operation_id AND t.native_receipt=operations.native_receipt)
		OR EXISTS(SELECT 1 FROM turn_targets x WHERE x.operation_id=operations.operation_id AND x.segment_id=g.segment_id)))
		AND NOT EXISTS(SELECT 1 FROM operations o WHERE o.logical_id=g.logical_id AND o.stage='unknown')
		AND NOT EXISTS(SELECT 1 FROM tail_fences f JOIN operations o USING(operation_id,logical_id) WHERE f.logical_id=g.logical_id AND o.kind='create'))))`

// SegmentArrival returns the verified native receipt which opened this segment.
func (s *Store) SegmentArrival(ctx context.Context, seg Segment) (Transfer, error) {
	return scanTransfer(s.db.QueryRowContext(ctx, transferSelect+` WHERE t.logical_id=? AND t.target_native=? AND t.result='verified' AND json_extract(t.dedup_map,'$.TargetSegment')=?`, seg.LogicalID, keyID(seg.Key), seg.ID))
}
func (s *Store) SegmentTurnCandidates(ctx context.Context, seg Segment) ([]Operation, error) {
	return s.turnCandidates(ctx, opSelect+` WHERE logical_id=? AND `+idleTurnCandidate+` AND `+eligibleSegmentTurn, seg.LogicalID, seg.ID)
}
