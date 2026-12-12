package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

func TestStartupDaemonSelection(t *testing.T) {
	const saved = "wss://saved.example/ws"
	const explicit = "wss://explicit.example/ws"
	const local = "ws://127.0.0.1:1234/ws"
	for _, tc := range []struct {
		name, address, envURL           string
		check, session, paired, offline bool
		last                            string
		want                            []string // successful and failed connection attempts in order
		fallback, fail                  bool
	}{
		{name: "first launch uses discovery", want: []string{local}},
		{name: "local identity", last: "local", want: []string{local}},
		{name: "restore with saved pairing only", last: saved, paired: true, want: []string{saved}},
		{name: "missing pairing", last: saved, want: []string{local}, fallback: true},
		{name: "insecure remembered transport", last: "ws://public.example/ws", paired: true, want: []string{local}, fallback: true},
		{name: "offline remote", last: saved, paired: true, offline: true, want: []string{saved, local}, fallback: true},
		{name: "session cannot silently move", last: saved, session: true, fail: true},
		{name: "offline session cannot silently move", last: saved, paired: true, offline: true, session: true, want: []string{saved}, fail: true},
		{name: "explicit flag > environment > history", last: saved, address: explicit, envURL: saved, want: []string{explicit}},
		{name: "environment URL", last: saved, envURL: explicit, want: []string{explicit}},
		{name: "explicit failure is final", last: "local", address: saved, offline: true, want: []string{saved}, fail: true},
		{name: "check ignores history", last: saved, paired: true, check: true, want: []string{local}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv(proto.EnvStateDir, dir)
			t.Setenv(proto.EnvURL, tc.envURL)
			t.Setenv(proto.EnvToken, "mogu_dev_environment")
			if err := endpoint.Write(dir, proto.Endpoint{URL: local, Token: "private", Socket: "/sandbox/sock"}); err != nil {
				t.Fatal(err)
			}
			if tc.last != "" {
				if err := config.SaveLastDaemon(tc.last, tc.last == "local"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.paired {
				if err := config.AddVerifiedDaemon(tc.last, "", "mogu_dev_saved", true); err != nil {
					t.Fatal(err)
				}
			}
			var attempted []string
			connect := func(_ context.Context, target client.Target) (*client.Client, proto.DaemonInfo, error) {
				attempted = append(attempted, target.URL)
				switch {
				case target.Local:
					if target.URL != local || target.Socket != "/sandbox/sock" || target.Token != "private" {
						t.Fatal("wrong discovery target")
					}
				case tc.address != "" || tc.envURL != "":
					if target.Token != "mogu_dev_flag" {
						t.Fatal("explicit connection lost its credential")
					}
				default:
					if target.Token != "mogu_dev_saved" || target.Socket != "" {
						t.Fatal("ambient credential or socket used to restore remote")
					}
				}
				if tc.offline && !target.Local {
					return nil, proto.DaemonInfo{}, errors.New("offline")
				}
				return nil, proto.DaemonInfo{DefaultCwd: target.URL}, nil
			}
			s, err := connectStartup(context.Background(), tc.address, "mogu_dev_flag", tc.check, tc.session, i18n.English, connect)
			if tc.fail != (err != nil) || !slices.Equal(attempted, tc.want) || (s.notice != "") != tc.fallback {
				t.Fatalf("attempted %v, notice %q, err %v", attempted, s.notice, err)
			}
			if err != nil {
				if tc.session && !strings.Contains(err.Error(), "session not opened") {
					t.Fatal(err)
				}
				return
			}
			last := tc.want[len(tc.want)-1]
			if s.local != (last == local) || s.info.DefaultCwd != last {
				t.Fatalf("wrong startup identity for %s", last)
			}
			if err := config.SaveLastDaemon("wss://another.example/ws", false); err != nil {
				t.Fatal(err)
			}
			attempted = nil
			if _, _, err := s.dial(context.Background()); err != nil || !slices.Equal(attempted, []string{last}) {
				t.Fatalf("reconnect changed target: %v %v", attempted, err)
			}
		})
	}
}
