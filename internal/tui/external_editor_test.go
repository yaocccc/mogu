package tui

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/yaocccc/mogu/internal/require"
)

func TestExternalDraftEditor(t *testing.T) {
	const before = "初稿\n\n"
	for _, scenario := range []string{"changed", "unchanged", "failed", "invalid", "stale", "closed", "switched"} {
		t.Run(scenario, func(t *testing.T) {
			m, tb := inspectorFixture(t, 120, 30, false)
			exe, err := os.Executable()
			require.NoError(t, err)
			t.Setenv("EDITOR", "'"+exe+"'")
			tb.editor.SetValue(before)
			var path string
			m.target.exec = func(cmd *exec.Cmd, cb tea.ExecCallback) tea.Cmd {
				return func() tea.Msg {
					path = cmd.Args[len(cmd.Args)-1]
					b, e := os.ReadFile(path)
					require.Thatf(t, e == nil && string(b) == before+"\n", "initial file: %q %v", b, e)
					st, e := os.Stat(path)
					require.That(t, e == nil && st.Mode().Perm() == 0600, "draft file not private")
					if scenario != "unchanged" {
						data := "更新\r\n"
						if scenario == "invalid" {
							data = "\xff"
						}
						if e = os.WriteFile(path, []byte(data), 0600); e != nil {
							t.Fatal(e)
						}
					}
					if scenario == "stale" {
						tb.editor.SetValue("newer")
					}
					if scenario == "closed" {
						m.tabs = nil
					}
					if scenario == "switched" {
						other := *tb
						other.id++
						m.tabs = append(m.tabs, &other)
						m.cur = &other
					}
					if scenario == "failed" {
						return cb(errors.New("exit 1"))
					}
					return cb(nil)
				}
			}
			settle(t, m, m.key(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl}))
			require.That(t, path != "", "key did not launch editor")
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("temporary file not removed: %v", err)
			}
			want := before
			switch scenario {
			case "changed", "switched":
				want = "更新"
			case "stale":
				want = "newer"
			}
			if got := tb.editor.Value(); got != want {
				t.Fatalf("draft: %q want %q", got, want)
			}
			require.That(t, scenario != "switched" || m.cur.editor.Value() == before, "changed focused tab")
			if scenario == "changed" {
				tb.editor.Update("tui.editor.undo", tea.KeyPressMsg{})
				if got := tb.editor.Value(); got != before {
					t.Fatalf("undo: %q", got)
				}
			}
		})
	}
}
