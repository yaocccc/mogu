package catalog

import "context"

// InboxReceipts snapshots only the accepted operations which still own a
// visible Inbox slot. A steer, an acknowledged fence or an earlier operation
// in the same session is not a reason for a startup native read.
func (s *Store) InboxReceipts(ctx context.Context, limit int) ([]Operation, error) {
	const query = opSelect + ` WHERE stage='accepted' AND error_category='terminal_unknown'
		AND kind IN ` + submitKinds + ` AND native_receipt<>''
		AND EXISTS (SELECT 1 FROM sessions s JOIN meta m ON m.key=?||s.logical_id
			WHERE s.logical_id=operations.logical_id AND s.state='visible' AND NOT s.hidden
			AND s.availability='available' AND json_extract(CAST(m.value AS TEXT),'$.Operation')=operations.operation_id)
		ORDER BY rowid DESC LIMIT ?`
	return collect(ctx, s.rd, nil, operation, query, inboxKey, limit)
}
