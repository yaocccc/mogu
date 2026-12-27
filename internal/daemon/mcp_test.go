package daemon

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
	"github.com/yaocccc/mogu/internal/require"
)

func TestWriterMCPFiltersGrant(t *testing.T) {
	var service writerMCP
	defer service.close()
	var bound []string
	tool := func(name string) mcp.Tool {
		return mcp.NewTool(name, name, nil, func(string) mcp.Handler[struct{}] {
			bound = append(bound, name)
			return func(context.Context, mcp.Call, struct{}) (mcp.Result, error) { return mcp.Result{}, nil }
		})
	}
	tools := []mcp.Tool{tool("create_subagent"), tool("send_message")}
	parent, _, release, err := service.issueTools(mcp.Grant{Tools: []string{"create_subagent", "send_message"}}, tools...)
	require.NoError(t, err)
	require.That(t, slices.Equal(bound, []string{"create_subagent", "send_message"}), bound)
	bound = nil
	child, _, revoke, err := service.issueTools(mcp.Grant{Tools: []string{"send_message"}}, tools...)
	require.NoError(t, err)
	require.That(t, parent == child && slices.Equal(bound, []string{"send_message"}), bound)
	release()
	release()
	require.That(t, service.service != nil, "released another writer's listener")
	revoke()
	require.That(t, service.service == nil, "last grant did not release listener")
	require.NoError(t, service.close())
	_, _, _, err = service.issue(mcp.Grant{})
	require.That(t, err == http.ErrServerClosed, "issued after shutdown")
}
