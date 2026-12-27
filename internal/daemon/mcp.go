package daemon

import (
	"crypto/rand"
	"net/http"
	"slices"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

// Writers share one daemon listener until the last grant is released.
// A session here is one acquisition, not a native ID or a client handle.
type writerMCP struct {
	mu      sync.Mutex
	service *mcp.Service
	closed  bool
	writers int
}

func (m *writerMCP) issue(grant mcp.Grant) (string, string, func(), error) {
	return m.issueTools(grant)
}

func (m *writerMCP) issueTools(grant mcp.Grant, tools ...mcp.Tool) (string, string, func(), error) {
	var allowed []mcp.Tool
	if grant.Ask != nil {
		allowed = append(allowed, mcp.AskQuestionTool(func(string) mcp.Host { return grant.Ask }))
	}
	for _, tool := range tools {
		if slices.Contains(grant.Tools, tool.Name()) {
			allowed = append(allowed, tool)
		}
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return "", "", nil, http.ErrServerClosed
	}
	if m.service == nil {
		service, err := mcp.Listen()
		if err != nil {
			m.mu.Unlock()
			return "", "", nil, err
		}
		m.service = service
	}
	service := m.service
	m.writers++
	m.mu.Unlock()

	// Binding and draining calls must not hold mu: a tool may open another writer.
	id := rand.Text()
	revoke := sync.OnceFunc(func() {
		service.Revoke(id)
		m.mu.Lock()
		m.writers--
		last := m.writers == 0 && m.service == service
		if last {
			m.service = nil
		}
		m.mu.Unlock()
		if last {
			_ = service.Close()
		}
	})
	token, err := service.Issue(id, allowed...)
	if err != nil {
		revoke()
		return "", "", nil, err
	}
	return service.URL(), token, revoke, nil
}

func (m *writerMCP) close() error {
	m.mu.Lock()
	m.closed = true
	service := m.service
	m.service = nil
	m.mu.Unlock()
	if service == nil {
		return nil
	}
	return service.Close()
}
