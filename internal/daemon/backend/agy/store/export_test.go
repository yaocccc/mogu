package store

func MaxHistoryImageBytesForTest() int { return maxHistoryImageBytes }

func (s *Store) SetMaxHistoryImageBytesForTest(n int) { s.maxHistoryImageBytes = n }
