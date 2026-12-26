//go:build linux

package daemon_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/require"
)

func TestColdPiInvalidCWDMutationWire(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, original, replacement string }{
		{"overlong", strings.Repeat("é", 16384) + "x", ""},
		{"nul", "a\x00b", ""},
		{"nul_before_clean", "/project", "/bad\x00/../project"},
	} {
		// Pad the shorter JSON value so only the CWD changes, not the file size.
		original, err := json.Marshal(tc.original)
		require.NoError(t, err)
		replacement, err := json.Marshal(tc.replacement)
		require.NoError(t, err)
		body := func(cwd []byte) string {
			padding := strings.Repeat(" ", max(len(original), len(replacement))-len(cwd))
			return `{"type":"session","version":3,"id":"native","cwd":` + string(cwd) + padding + "}\n" +
				`{"type":"message","id":"msg","parentId":null,"message":{"role":"user","content":"seed"}}` + "\n"
		}
		for _, visibility := range []string{"visible", "hidden"} {
			for _, action := range []string{"rename", "delete"} {
				t.Run(tc.name+"/"+visibility+"/"+action, func(t *testing.T) {
					t.Parallel()
					_, cfg := coldPiFixture(t)
					dir := filepath.Join(cfg.BackendConfigs[0].Root, "sessions", "cold")
					require.NoError(t, os.MkdirAll(dir, 0700))
					path := filepath.Join(dir, "native.jsonl")
					require.NoError(t, os.WriteFile(path, []byte(body(original)), 0600))
					f, _ := recoveryDaemon(t, cfg)
					w := recoveryPeer(t, f)
					row := singleDiscoveredRow(t, w)
					require.That(t, row.File == path && row.NativeID == "native" && row.LogicalID != "")
					if visibility == "hidden" {
						w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
					}
					initial, err := os.Stat(path)
					require.NoError(t, err)
					before := body(replacement)
					require.NoError(t, os.WriteFile(path, []byte(before), 0600))
					current, err := os.Stat(path)
					require.NoError(t, err)
					require.That(t, os.SameFile(initial, current) && initial.Size() == current.Size())

					var reply *proto.Error
					if action == "rename" {
						reply = w.wait(w.send(proto.MethodSessionsRename, proto.SessionsRenameParams{LogicalID: row.LogicalID, Name: "new title"}), nil)
					} else {
						reply = w.wait(w.send(proto.MethodSessionsDelete, proto.SessionsDeleteParams{LogicalID: row.LogicalID}), nil)
					}
					after, err := os.ReadFile(path)
					require.Thatf(t, err == nil && string(after) == before, "mutation changed file: %d -> %d bytes, err=%v reply=%v", len(before), len(after), err, reply)
					if action == "rename" {
						ls := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: visibility == "hidden"})
						require.That(t, reply == nil && len(ls.Sessions) == 1 && ls.Sessions[0].Name == "new title", reply, ls)
					} else {
						require.That(t, reply != nil && reply.Code == proto.CodeUnavailable, reply)
					}
				})
			}
		}
	}
}

func TestColdPiNativeMutationWire(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, reason string }{
		{"empty", ""}, {"relative", ""}, {"absolute", ""},
		{"boundary", ""}, {"hidden_boundary", ""}, {"hidden_empty", ""}, {"hidden_absolute", ""},
		{"hidden_relative", ""}, {"hidden_changed_cwd", "unverified_identity"},
		{"replaced", "unverified_identity"}, {"changed_id", "unverified_identity"}, {"changed_cwd", "cwd_changed"},
	} {
		for _, action := range []string{"rename", "delete"} {
			t.Run(tc.name+"/"+action, func(t *testing.T) {
				t.Parallel()
				_, cfg := coldPiFixture(t)
				cwd := cfg.Cwd
				switch tc.name {
				case "boundary", "hidden_boundary":
					cwd = strings.Repeat("é", 16384) // exactly 32768 bytes
				case "empty", "hidden_empty":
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
				if strings.HasPrefix(tc.name, "hidden_") {
					w.call(proto.MethodSessionsHide, proto.LogicalRef{LogicalID: row.LogicalID}, nil)
					if action == "rename" {
						w.fails(proto.CodeUnavailable, proto.MethodSessionsRename, proto.SessionsRenameParams{File: row.File, Name: "not public"})
					}
				}
				before, err := os.ReadFile(row.File)
				require.NoError(t, err)
				// A replacement inode or ID gives discovery a second native key.
				// Keep the mutation and its readback on the original catalog row.
				if tc.name == "replaced" || tc.name == "changed_id" {
					f.s.StopDiscovery()
				}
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
				if action == "rename" || tc.reason != "" {
					for _, path := range paths {
						after, err := os.ReadFile(path)
						require.That(t, err == nil && bytes.Equal(before, after), "rejected mutation changed", path, err)
					}
					if action == "rename" {
						ls := callResult[proto.SessionsListResult](w, proto.MethodSessionsList, proto.SessionsListParams{Hidden: strings.HasPrefix(tc.name, "hidden_")})
						require.That(t, reply == nil && len(ls.Sessions) == 1 && ls.Sessions[0].Name == "new title", reply, ls)
					} else {
						require.That(t, reply != nil && reply.Code == proto.CodeUnavailable && reply.Reason == tc.reason, reply)
					}
					return
				}
				require.That(t, reply == nil, reply)
				requireMemberDeleted(t, row.File)
				w.fails(proto.CodeNotFound, proto.MethodSessionsRestore, proto.LogicalRef{LogicalID: row.LogicalID})
			})
		}
	}
}
