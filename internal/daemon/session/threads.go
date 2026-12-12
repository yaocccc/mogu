package session

import "github.com/yaocccc/mogu/internal/threads"

type ThreadRow = threads.Row

func ThreadRows(list []Summary) []ThreadRow {
	nodes := make([]threads.Node, len(list))
	for i, s := range list {
		nodes[i] = threads.Node{Path: s.Path, Parent: s.ParentSession, ID: s.ID, Modified: s.Modified}
		if s.Fork != nil {
			nodes[i].SourceID = s.Fork.SourceID
		}
	}
	return threads.Order(nodes)
}

func ThreadPrefix(depth int) string { return threads.Prefix(depth) }
