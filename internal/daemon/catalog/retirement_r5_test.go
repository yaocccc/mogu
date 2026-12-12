package catalog

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
	"github.com/yaocccc/mogu/internal/require"
)

func TestR5RetireUnpermittedPiGuards(t *testing.T) {
	for _, mode := range []string{"bound", "wrong_creation", "wrong_inode", "create_unknown", "permitted", "negative_receipt"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			s := testStore(t, "")
			id := observe(t, s, "source", native("cx", "source", "/work")).ID
			must := func(err error) {
				t.Helper()
				require.NoError(t, err)
			}
			i := Intent{LogicalID: id, OperationID: "create", Instance: "target", Kind: "pi", Namespace: "/fixture", CWD: "/work", ReservedPath: "sub/test.jsonl"}
			m := driver.Metadata{Key: driver.NativeKey{Kind: "pi", Namespace: i.Namespace, ID: "created", Discriminator: "1.a:" + i.ReservedPath}, CWD: i.CWD}
			_, err := s.BeginCreate(ctx, i)
			must(err)
			must(s.RecordCreateLease(ctx, i.OperationID, i.ReservedPath, "1.a"))
			if mode == "create_unknown" {
				must(s.MarkCreateUnknown(ctx, i.OperationID))
			} else {
				_, err = s.CommitCreate(ctx, i.OperationID, i.Instance, m)
				must(err)
			}
			op, key := i.OperationID, m.Key
			switch mode {
			case "wrong_creation":
				op = "another-create"
			case "wrong_inode":
				key.Discriminator = "1.b:" + i.ReservedPath
			case "permitted", "negative_receipt":
				p := planFor(t, s, id, "send", m.Key, "source-cursor", "", 1)
				must(s.BeginTransfer(ctx, p))
				if mode == "negative_receipt" {
					must(s.FailTransfer(ctx, p.OperationID, true, "negative"))
				}
			}
			err = s.RetireUnpermittedPi(ctx, id, op, key)
			require.That(t, (err == nil) == (mode == "bound"), mode, err)
			if mode == "create_unknown" {
				saved, err := s.Operation(ctx, op)
				must(err)
				require.That(t, saved.State == "create_unknown", saved)
				return
			}
			state, err := s.CandidateState(ctx, id, m.Key)
			must(err)
			require.That(t, (state == "retired") == (mode == "bound"), mode, state)
		})
	}
}
