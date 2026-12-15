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
	"github.com/yaocccc/mogu/internal/require"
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
		fallback, fail, refused         bool
	}{
		{name: "first launch uses discovery", want: []string{local}},
		{name: "local identity", last: "local", want: []string{local}},
		{name: "restore with saved pairing only", last: saved, paired: true, want: []string{saved}},
		{name: "missing pairing", last: saved, want: []string{local}, fallback: true},
		{name: "insecure remembered transport", last: "ws://public.example/ws", paired: true, want: []string{local}, fallback: true},
		{name: "offline remote", last: saved, paired: true, offline: true, want: []string{saved, local}, fallback: true},
		{name: "refused remote", last: saved, paired: true, refused: true, want: []string{saved, local}, fallback: true},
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
			require.NoError(t, endpoint.Write(dir, proto.Endpoint{URL: local, Token: "private", Socket: "/sandbox/sock"}))
			if tc.last != "" {
				require.NoError(t, config.SaveLastDaemon(tc.last, tc.last == "local"))
			}
			if tc.paired {
				require.NoError(t, config.AddVerifiedDaemon(tc.last, "", "mogu_dev_saved", true))
			}
			var attempted []string
			connect := func(_ context.Context, target client.Target) (*client.Client, proto.DaemonInfo, error) {
				attempted = append(attempted, target.URL)
				switch {
				case target.Local:
					require.That(t, target.URL == local && target.Socket == "/sandbox/sock" && target.Token == "private", "wrong discovery target")
				case tc.address != "" || tc.envURL != "":
					require.That(t, target.Token == "mogu_dev_flag", "explicit connection lost its credential")
				default:
					require.That(t, target.Token == "mogu_dev_saved" && target.Socket == "", "ambient credential or socket used to restore remote")
				}
				if tc.offline && !target.Local {
					return nil, proto.DaemonInfo{}, errors.New("offline")
				}
				if tc.refused && !target.Local {
					return nil, proto.DaemonInfo{}, client.ErrUnauthorized
				}
				return nil, proto.DaemonInfo{DefaultCwd: target.URL}, nil
			}
			s, err := connectStartup(context.Background(), tc.address, "mogu_dev_flag", tc.check, tc.session, i18n.English, connect)
			if tc.fail != (err != nil) || !slices.Equal(attempted, tc.want) || (s.notice != "") != tc.fallback {
				t.Fatalf("attempted %v, notice %q, err %v", attempted, s.notice, err)
			}
			if err != nil {
				require.That(t, !tc.session || strings.Contains(err.Error(), "session not opened"), err)
				return
			}
			last := tc.want[len(tc.want)-1]
			require.That(t, (s.refused != "") == tc.refused && (!tc.refused || s.refused == saved))
			require.Thatf(t, s.local == (last == local) && s.info.DefaultCwd == last, "wrong startup identity for %s", last)
			require.NoError(t, config.SaveLastDaemon("wss://another.example/ws", false))
			attempted = nil
			if _, _, err := s.dial(context.Background()); err != nil || !slices.Equal(attempted, []string{last}) {
				t.Fatalf("reconnect changed target: %v %v", attempted, err)
			}
		})
	}
}
