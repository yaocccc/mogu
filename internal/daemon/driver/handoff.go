package driver

import "context"

// SettingsPrefix ties the last setup entry to the authenticated boundary
// immediately before it. An empty Last means no such evidence.
type SettingsPrefix struct {
	After, BaseFingerprint, Last string
}

// AtStart allows a target to append settings but no other entry before
// the prompt. The original native boundary must still match exactly.
func (h History) AtStart(cursor, fingerprint string) bool {
	if fingerprint == "" {
		return false
	}
	if h.Through == cursor {
		return h.Fingerprint == fingerprint
	}
	s := h.Settings
	return len(h.Records) == 0 && s.Last != "" && s.Last == h.Through &&
		s.After == cursor && s.BaseFingerprint == fingerprint
}

// FirstUserAt proves placement without replacing the native parent ID.
func (h History) FirstUserAt(cursor, fingerprint string) bool {
	if len(h.Records) == 0 || h.Records[0].Role != "user" {
		return false
	}
	parent := h.Records[0].Parent
	s := h.Settings
	return parent == cursor || s.Last != "" && parent == s.Last && s.After == cursor &&
		fingerprint != "" && s.BaseFingerprint == fingerprint
}

// PublicHistory authorizes only branch-authenticated conversation text.
// The Markdown formatter masks credential values before copying any text.
type PublicHistory interface {
	PublicRecord(NativeKey, Record) bool
}

// HandoffExport preserves the previous segmented transfer policy for legacy fixtures.
// Required is independent of Allowed: an unexportable required constraint
// must stop the transfer rather than be silently omitted.
type HandoffExport interface {
	ExportRecord(NativeKey, Record) (allowed, required bool)
}

// PrefixTarget supplies a conservative remaining prefix budget (bytes, after
// the actual input and output reserve), and authenticates an accepted input's
// native position. A page cursor or match on text is not receipt correlation.
type PrefixTarget interface {
	PrefixBudget(context.Context, string, Input) (int, error)
	ReadAcceptedInput(context.Context, NativeKey, Receipt) (prior History, record Record, err error)
}

// RecoverablePrefixTarget can independently correlate a saved receipt to a
// native user item after the sending generation is gone. Reading bytes by a
// saved item ID alone is insufficient. The optional saved item may be empty;
// in that case only the original native receipt can locate it. Implementations
// without that evidence must refuse. Plain Pi RPC does not offer this.
type RecoverablePrefixTarget interface {
	RecoverReceipt(context.Context, NativeKey, string, string) (Receipt, error)
}

type LiveHistoryReader interface {
	ReadLiveHistory(context.Context, string) (History, error)
}
