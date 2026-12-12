package daemon

import "context"

func (s *Server) recoverCreates(ctx context.Context) error {
	pending, err := s.index.PendingCreates(ctx)
	if err != nil {
		return err
	}
	// The current intent format stores a reservation, not a durable native
	// response. Preserve ownership uncertainty; let unrelated directories
	// publish even if the crashed process never reported the allocated ID.
	for _, i := range pending {
		if err := s.index.MarkCreateUnknown(ctx, i.OperationID); err != nil {
			return err
		}
	}
	return nil
}
