//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestColdPiNativeMutationWire(t *testing.T) {
	for _, tc := range []struct{ name, reason string }{
		{"empty", ""}, {"relative", ""}, {"absolute", ""},
		{"hidden_relative", ""}, {"hidden_changed_cwd", "unverified_identity"},
		{"replaced", "unverified_identity"}, {"changed_id", "unverified_identity"}, {"changed_cwd", "cwd_changed"},
	} {
		for _, action := range []string{"rename", "delete"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				cfg := recoveryPiConfig(t)
				cwd := cfg.Cwd
				switch tc.name {
				case "empty":
					cwd = ""
				case "relative", "changed_cwd", "hidden_relative", "hidden_changed_cwd":
					cwd = "project"
				}
				writeColdPiTitle(t, fixture{root: cwd, agent: cfg.BackendConfigs[0].Root}, "native", "seed", "")
				f, _ := recoveryDaemon(t, cfg)
				w := recoveryPeer(t, f)
				row := singleDiscoveredRow(t, w)
				require.That(t, row.LogicalID != "" && row.NativeID == "native" && row.File != "" && row.Session == "", row)
				// Hidden mutations use the logical owner directly, without a file alias check.
				if tc.name == "hidden_relative" || tc.name == "hidden_changed_cwd" {
					w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
				}
				before, err := os.ReadFile(row.File)
				require.NoError(t, err)
				// Change only the inode, or only one header field on the selected inode.
				paths := []string{row.File}
				switch tc.name {
				case "replaced":
					require.NoError(t, os.Rename(row.File, row.File+".away"))
					paths = append(paths, row.File+".away")
				case "changed_id":
					before = bytes.Replace(before, []byte(`"native"`), []byte(`"another"`), 1)
				case "changed_cwd", "hidden_changed_cwd":
					before = bytes.Replace(before, []byte(`"project"`), []byte(`"another"`), 1)
				}
				if tc.reason != "" {
					require.NoError(t, os.WriteFile(row.File, before, 0600))
				}

				var reply *proto.Error
				if action == "rename" {
					reply = w.wait(w.send(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "new title"}), nil)
				} else {
					reply = w.wait(w.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID}), nil)
				}
				require.That(t, len(liveList(w)) == 0, "mutation restored a session")
				_, err = os.Stat(filepath.Join(f.root, "wire.jsonl"))
				require.That(t, os.IsNotExist(err), "mutation started Pi", err)
				if tc.reason != "" {
					for _, path := range paths {
						after, err := os.ReadFile(path)
						require.That(t, err == nil && bytes.Equal(before, after), "rejected mutation changed", path, err)
					}
					require.That(t, reply != nil && reply.Code == proto.CodeUnavailable && reply.Reason == tc.reason, reply)
					return
				}
				require.That(t, reply == nil, reply)
				if action == "delete" {
					requireMemberDeleted(t, row.File)
					w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: row.LogicalID})
					return
				}
				after, err := os.ReadFile(row.File)
				require.That(t, err == nil && bytes.HasPrefix(after, before), "rename rewrote history", err)
				var entry struct{ Type, Name string }
				require.NoError(t, json.Unmarshal(after[len(before):], &entry))
				require.That(t, entry.Type == "session_info" && entry.Name == "new title", entry)
			})
		}
	}
}
