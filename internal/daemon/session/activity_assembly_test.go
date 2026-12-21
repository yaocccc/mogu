package session_test

import (
	"context"

	codex "github.com/yaocccc/mogu/internal/daemon/backend/codex/activity"
	pi "github.com/yaocccc/mogu/internal/daemon/backend/pi/activity"
	"github.com/yaocccc/mogu/internal/daemon/session"
)

func piSource(root string) session.ActivitySource {
	return pi.Source{AgentDir: root}
}

func codexActivity(home func(context.Context) (string, error)) session.ActivitySource {
	return codex.Source{Home: home}
}

func codexSource(root string) session.ActivitySource {
	return codexActivity(func(context.Context) (string, error) { return root, nil })
}
