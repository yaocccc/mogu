package driver

import "maps"

// LocatorPolicy describes durable native identity, not permission to access
// a store. Implementations are immutable, pure and safe under catalog locks.
// An empty result is never a valid path, object, reservation or receipt.
type LocatorPolicy interface {
	Locate(NativeKey) (relative, object string, ok bool)
	EncodePath(relative string) (reservation string, ok bool)
	DecodePath(reservation string) (relative string, ok bool)
	EncodeLease(object string) (receipt string, ok bool)
	DecodeLease(receipt string) (object string, ok bool)
}

type IdleEvidence uint8

const (
	BranchEvidence IdleEvidence = iota + 1
	ReceiptEvidence
)

// The zero policy supports exact keys without inferring any other identity,
// native mutation authority or idle proof from the driver's method set.
type IndexPolicy struct {
	Locator         LocatorPolicy
	NativeMutation  bool
	MissingDeletion bool
	IdleEvidence    IdleEvidence
}

// IndexFormat is a snapshot of linked formats, independent of configured
// instances. The physical table identifier is assembly data, not adapter SQL.
type IndexFormat struct {
	settings string
	policies map[string]IndexPolicy
}

func NewIndexFormat(settings string, policies map[string]IndexPolicy) IndexFormat {
	return IndexFormat{settings: settings, policies: maps.Clone(policies)}
}

func (f IndexFormat) SettingsTable() string          { return f.settings }
func (f IndexFormat) Policy(kind string) IndexPolicy { return f.policies[kind] }
