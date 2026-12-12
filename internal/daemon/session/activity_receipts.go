package session

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
)

// Receipts are an optimization, never the source of statistics. A missing
// receipt only causes a replay; the durable event keys decide what is new.
type sourceReceipt struct {
	Sig         sourceVersion
	Zone        string
	Day, Future int
}
type sourceVersion struct {
	Size, Modified int64
	Sample         string
}
type activityReceipts struct{ previous, current map[string]sourceReceipt }

func sourceSignature(f *os.File, st os.FileInfo) (sourceVersion, error) {
	hash := sha256.New()
	const sample = 256
	for _, off := range []int64{0, max(0, st.Size()-sample)} {
		if _, e := io.Copy(hash, io.NewSectionReader(f, off, min(sample, st.Size()-off))); e != nil {
			return sourceVersion{}, e
		}
	}
	return sourceVersion{st.Size(), st.ModTime().UnixNano(), hex.EncodeToString(hash.Sum(nil))}, nil
}
func loadReceipts(path string) *activityReceipts {
	r := &activityReceipts{current: map[string]sourceReceipt{}}
	if ok, _ := readLedgerJSON(path, &r.previous); !ok {
		r.previous = nil // json.Unmarshal may have populated a partial map.
	}
	return r
}
