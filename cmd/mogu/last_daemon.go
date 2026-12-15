package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/yaocccc/mogu/internal/client"
	"github.com/yaocccc/mogu/internal/proto"
	"github.com/yaocccc/mogu/internal/tui"
	"github.com/yaocccc/mogu/internal/tui/config"
	"github.com/yaocccc/mogu/internal/tui/i18n"
)

type startupDaemon struct {
	c       *client.Client
	info    proto.DaemonInfo
	dial    tui.Dialer // also used for reconnecting to the chosen target
	local   bool
	notice  string // nonempty when local discovery is a fallback, not a choice
	refused string // saved endpoint that already rejected our device pairing
}

// connectStartup chooses a target once. A reconnect can rediscover its socket
// or reload its own pairing, but never reinterprets the last-daemon preference.
func connectStartup(ctx context.Context, address, token string, check, session bool, lang i18n.Language, connect func(context.Context, client.Target) (*client.Client, proto.DaemonInfo, error)) (startupDaemon, error) {
	if address == "" {
		address = os.Getenv(proto.EnvURL)
	}
	s := startupDaemon{local: address == ""}
	try := func(resolve func() (client.Target, error)) error {
		s.dial = func(ctx context.Context) (*client.Client, proto.DaemonInfo, error) {
			target, err := resolve()
			if err != nil {
				return nil, proto.DaemonInfo{}, err
			}
			return connect(ctx, target)
		}
		attempt, done := context.WithTimeout(ctx, 8*time.Second)
		defer done()
		var err error
		s.c, s.info, err = s.dial(attempt)
		return err
	}
	if !s.local {
		err := try(func() (client.Target, error) { return resolveTarget(address, token) })
		return s, err
	}
	if !check {
		key, err := config.LastDaemon()
		if err == nil && key != "" && key != config.LocalDaemonAliasKey {
			err = try(func() (client.Target, error) { return remoteTarget(key, "") })
			if err == nil {
				s.local = false
				return s, nil
			}
			if errors.Is(err, client.ErrUnauthorized) || errors.Is(err, client.ErrNotPaired) {
				s.refused = key
			}
		}
		if err != nil {
			if session {
				return s, errors.New(lang.Text("Cannot restore the last daemon; session not opened. Check its availability and pairing, or specify --url.", "无法恢复上次连接的 daemon，未打开会话。请检查连接和配对，或通过 --url 指定地址。"))
			}
			s.notice = lang.Text("Could not restore the last daemon; using local discovery. Check the address and saved pairing.", "无法恢复上次连接的 daemon，改用本机发现。请检查地址和已保存的配对。")
		}
	}
	err := try(client.DiscoverLocal)
	return s, err
}
