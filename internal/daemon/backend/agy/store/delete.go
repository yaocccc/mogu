//go:build unix

package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"

	"github.com/yaocccc/mogu/internal/daemon/backend/fsutil"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

// clean accepts prefixes. ValidID alone is only a filename check.
var fullID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func (s Scope) OwnsDeletionKey(k driver.NativeKey) bool {
	return fullID.MatchString(k.ID) && s.Owns(k)
}

// DeletionTarget checks only the selected DB. Its absence alone is not
// enough to clear an archived entry without a successful native clean.
func (s Scope) DeletionTarget(k driver.NativeKey) (os.FileInfo, error) {
	if !s.OwnsDeletionKey(k) || s.Verify() != nil || checkDirOwned(s.ConversationsDir()) != nil {
		return nil, ErrOwnership
	}
	st, err := checkRegularOwned(s.ConversationPath(k.ID))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !session.SingleLink(st) || st.Mode().Perm()&0022 != 0 {
		return nil, ErrOwnership
	}
	return st, nil
}

// ConfirmMissing is only for archived entries whose DB was already absent.
// A failed native clean can leave its summary or uploaded files behind.
func (s Scope) ConfirmMissing(ctx context.Context, k driver.NativeKey) error {
	if !s.OwnsDeletionKey(k) || s.Verify() != nil {
		return ErrOwnership
	}
	unconfirmed := errors.New("agy conversation database missing; cannot confirm removal of its summary and uploads")
	uploads := filepath.Join(s.Root(), "brain", k.ID, ".user_uploaded")
	if info, _, err := fsutil.CheckTrustedRoot(uploads, true); err != nil || info != nil {
		return unconfirmed
	}
	if !s.summaryAbsent(ctx, k.ID) {
		if err := ctx.Err(); err != nil {
			return err
		}
		return unconfirmed
	}
	if current, err := s.DeletionTarget(k); err != nil || current != nil {
		return ErrOwnership
	}
	return ctx.Err()
}

func (s Scope) summaryAbsent(ctx context.Context, id string) bool {
	db, err := openReadOnly(ctx, s.SummariesPath(), "conversation_summaries")
	if err != nil {
		return os.IsNotExist(err)
	}
	defer db.Close()
	if !db.tables["conversation_summaries"] {
		return false
	}
	var found bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM conversation_summaries WHERE conversation_id=?)`, id).Scan(&found)
	return err == nil && !found && db.verify() == nil
}
