package catalog

import "context"

// InboxReceipts snapshots only the accepted operations which still own a
// visible Inbox slot. A steer, an acknowledged fence or an earlier operation
// in the same session is not a reason for a startup native read.
func (s *Store) InboxReceipts(ctx context.Context) ([]Operation, error) {
	const query = opSelect + ` JOIN meta m ON operation_id=json_extract(CAST(m.value AS TEXT),'$.Operation')
		WHERE m.key GLOB 'inbox:*' AND m.key=?||logical_id
		AND stage='accepted' AND error_category='terminal_unknown'
		AND kind IN ` + submitKinds + ` AND native_receipt<>''
		AND EXISTS (SELECT 1 FROM sessions s WHERE s.logical_id=operations.logical_id
			AND s.state='visible' AND NOT s.hidden AND s.availability='available')
		ORDER BY operations.rowid DESC`
	return collect(ctx, s.rd, nil, operation, query, inboxKey)
}
