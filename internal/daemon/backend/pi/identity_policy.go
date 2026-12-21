package pi

import (
	"strings"
	"unicode/utf8"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func IndexPolicy() driver.IndexPolicy {
	return driver.IndexPolicy{
		Locator: indexLocator{}, NativeMutation: true, MissingDeletion: true,
		IdleEvidence: driver.BranchEvidence,
	}
}

// These prefixes are persisted v10 data. An inode lease follows a rename;
// it can fence discovery but never authenticate a creation response.
const (
	pathPrefix  = "pi-path:"
	leasePrefix = "pi-lease:"
)

type indexLocator struct{}

func validIndexToken(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func indexPath(rel string) bool {
	return validIndexToken(rel, 8192) && validRelative(rel)
}

func indexObject(tag string) bool {
	return validIndexToken(tag, 128) && !strings.Contains(tag, ":")
}

func (indexLocator) Locate(k driver.NativeKey) (relative, object string, ok bool) {
	tag, rel, ok := SplitLocator(k)
	return rel, tag, ok && k.Kind == "pi" && validIndexToken(rel, 8192) && indexObject(tag)
}

func (indexLocator) EncodePath(rel string) (string, bool) {
	if !indexPath(rel) {
		return "", false
	}
	return pathPrefix + rel, true
}

func (indexLocator) DecodePath(raw string) (string, bool) {
	rel, ok := strings.CutPrefix(raw, pathPrefix)
	return rel, ok && indexPath(rel)
}

func (indexLocator) EncodeLease(tag string) (string, bool) {
	if !indexObject(tag) {
		return "", false
	}
	return leasePrefix + tag, true
}

func (indexLocator) DecodeLease(raw string) (string, bool) {
	tag, ok := strings.CutPrefix(raw, leasePrefix)
	return tag, ok && indexObject(tag)
}
