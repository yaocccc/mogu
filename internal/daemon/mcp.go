package daemon

import (
	"crypto/rand"
	"net/http"
	"sync"

	"github.com/yaocccc/mogu/internal/daemon/mcp"
)

// Writers share one daemon listener until the last grant is released.
// A session here is one acquisition, not a native ID or a client handle.
type writerMCP struct {
	mu      sync.Mutex
	service *mcp.Service
	closed  bool
	binding map[string]mcp.Host
}

func (m *writerMCP) issue(host mcp.Host) (string, string, func(), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", "", nil, http.ErrServerClosed
	}
	if m.service == nil {
		service, err := mcp.Listen(mcp.AskQuestionTool(func(id string) mcp.Host {
			return m.binding[id]
		}))
		if err != nil {
			return "", "", nil, err
		}
		m.service = service
		m.binding = make(map[string]mcp.Host)
	}
	// Issue binds the host synchronously under mu.
	id := rand.Text()
	m.binding[id] = host
	token, err := m.service.Issue(id)
	if err != nil {
		m.revokeLocked(id)
		return "", "", nil, err
	}
	service := m.service
	return service.URL(), token, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.service == service {
			m.revokeLocked(id)
		}
	}, nil
}

func (m *writerMCP) revokeLocked(id string) {
	delete(m.binding, id)
	if len(m.binding) == 0 {
		_ = m.stopLocked() // Close also revokes the final grant.
	} else {
		m.service.Revoke(id)
	}
}

func (m *writerMCP) close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	return m.stopLocked()
}

func (m *writerMCP) stopLocked() error {
	if m.service == nil {
		return nil
	}
	service := m.service
	m.service, m.binding = nil, nil
	return service.Close()
}
