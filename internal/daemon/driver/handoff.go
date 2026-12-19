package driver

import "context"

// PublicHistory authorizes only branch-authenticated conversation text.
// The Markdown formatter masks credential values before copying any text.
type PublicHistory interface {
	PublicRecord(NativeKey, Record) bool
}

type LiveHistoryReader interface {
	ReadLiveHistory(context.Context, string) (History, error)
}
