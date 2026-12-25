//go:build unix

package agy_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/backend/agy"
	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestDirectoryTrustRequiresRegisteredOwner(t *testing.T) {
	d, _, _ := newTestDriver(t)
	wrapper := struct{ *agy.Driver }{d}
	require.That(t, d.SupportsDirectoryTrust(d), "native driver did not opt in")
	require.That(t, !wrapper.SupportsDirectoryTrust(wrapper), "wrapper inherited directory trust")
	var nilDriver *agy.Driver
	require.That(t, !nilDriver.SupportsDirectoryTrust(nilDriver), "nil driver opted in")
}

func TestApproveOnceRefusesUntrustedStorageRoot(t *testing.T) {
	d, root, cwd := newTestDriver(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	b, err := d.Open(ctx, driver.OpenRequest{CWD: cwd, Epoch: 1})
	require.NoError(t, err)
	defer b.Close()

	sub, err := b.(driver.RequestRunner).StartRequest(ctx, driver.Input{OperationID: "op-scope", Text: "perm:run_command"}, nil)
	require.NoError(t, err)
	ev := waitForEvent(t, b, 5*time.Second, func(e driver.Event) bool { return e.Kind == driver.ApprovalRequested })
	require.That(t, ev.Dialog != nil && ev.Dialog.CanApproveOnce, ev)

	// Make the storage root group-writable so Scope().Check fails closed.
	require.NoError(t, os.Chmod(root, 0o777))
	t.Cleanup(func() { _ = os.Chmod(root, 0o700) })

	err = b.(driver.Responder).Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		ApproveOnce: true,
	})
	require.That(t, errors.Is(err, driver.ErrAnswerNotWritten), err)

	// Cancelling the pending permission still works even while root is untrusted.
	require.NoError(t, b.(driver.Responder).Answer(ctx, driver.Answer{
		Source:      b.Source(),
		ID:          ev.Dialog.ID,
		OperationID: ev.OperationID,
		ItemID:      ev.ItemID,
		Cancelled:   true,
	}))
	out := <-sub.Done
	require.That(t, out.State == driver.Accepted, out)
}
