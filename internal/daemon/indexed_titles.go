package daemon

import (
	"sync"
	"time"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

const (
	titleBatchSize = 20
	// Keep a search burst below the driver's 16K LRU capacity. Otherwise a
	// refresh after eviction can continuously requeue the start of a huge
	// search. All rows are still checked against the in-memory titles.
	titleSearchBudget = 16000
)

type titleJob struct {
	instance string
	req      driver.TitleRequest // native identity, cwd and catalog version
}

type titleBatch struct {
	instance string
	reader   driver.CachedTitleReader
	requests []driver.TitleRequest
}

type titleQueue struct {
	mu       sync.Mutex
	pending  map[titleJob]bool // true: queued or running; false: failed this burst
	searched map[string]int
	pages    chan titleBatch
	search   chan titleBatch
	changed  chan struct{}
}

func (s *Server) startIndexedTitles() {
	q := &s.titles
	q.pending = make(map[titleJob]bool)
	q.searched = make(map[string]int)
	q.pages = make(chan titleBatch, 64)
	q.search = make(chan titleBatch, titleSearchBudget/titleBatchSize)
	q.changed = make(chan struct{}, 1)
	s.wg.Go(s.readIndexedTitles)
	s.wg.Go(s.notifyIndexedTitles)
}

// Only consult memory on the peer's request loop. All peers share a bounded
// queue, including work already handed off to the native reader.
func (s *Server) indexedTitles(instance string, requests []driver.TitleRequest, search bool) (map[driver.NativeKey]driver.Title, bool) {
	i, _ := s.backends.Lookup(instance)
	reader, ok := i.Driver.(driver.CachedTitleReader)
	if !ok || s.ctx.Err() != nil {
		return nil, false
	}
	q := &s.titles
	queue := q.pages
	if search {
		queue = q.search
	}
	found := make(map[driver.NativeKey]driver.Title, len(requests))
	var pending bool
	q.mu.Lock()
	defer q.mu.Unlock()
	var batch []driver.TitleRequest
	for _, req := range requests {
		if title, ok := reader.CachedTitle(req); ok {
			found[req.Key] = title
			continue
		}
		job := titleJob{instance, req}
		if active, known := q.pending[job]; known {
			pending = pending || active
			continue
		}
		if search && q.searched[instance] >= titleSearchBudget || len(q.pending) >= 2*titleSearchBudget {
			continue
		}
		pending = true
		// Producers are serialized by mu. Never wait on a full queue: its
		// completion notification lets the client retry the remaining rows.
		if len(queue) == cap(queue) {
			continue
		}
		if search {
			q.searched[instance]++
		}
		q.pending[job] = true
		batch = append(batch, req)
		if len(batch) == titleBatchSize {
			queue <- titleBatch{instance, reader, batch}
			batch = nil
		}
	}
	if len(batch) > 0 {
		queue <- titleBatch{instance, reader, batch}
	}
	return found, pending
}

func (s *Server) readIndexedTitles() {
	q := &s.titles
	for s.ctx.Err() == nil {
		// Give newly visible pages priority over speculative search reads.
		var batch titleBatch
		select {
		case batch = <-q.pages:
		default:
			select {
			case <-s.ctx.Done():
				return
			case batch = <-q.pages:
			case batch = <-q.search:
			case <-time.After(time.Minute):
				// Expire negative results only after a quiet minute, not in
				// the middle of slow searches that generate their own refreshes.
				q.mu.Lock()
				if len(q.pages) == 0 && len(q.search) == 0 {
					clear(q.pending)
					clear(q.searched)
				}
				q.mu.Unlock()
				continue
			}
		}
		batch.reader.ReadTitles(s.ctx, batch.requests)
		q.mu.Lock()
		for _, req := range batch.requests {
			job := titleJob{batch.instance, req}
			if _, ok := batch.reader.CachedTitle(req); ok {
				delete(q.pending, job)
			} else {
				q.pending[job] = false
			}
		}
		q.mu.Unlock()
		// Even a failed batch resolves titlesPending. Never wake the scanner.
		select {
		case q.changed <- struct{}{}:
		default:
		}
	}
}

// Coalesce completions independently of native I/O: a slow next batch must
// not hide a ready page, and a busy search must not defer the last refresh.
func (s *Server) notifyIndexedTitles() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.titles.changed:
		}
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		select {
		case <-s.titles.changed:
		default:
		}
		s.notifyIndexedSessions()
	}
}
