package pirpc

import (
	"testing"

	"github.com/yaocccc/mogu/internal/daemon/driver"
)

func TestUnexpectedOrConflictingDisposition(t *testing.T) {
	for _, raw := range []string{
		`{"disposition":"queued"}`,
		`{"disposition":"queued","disposition":"handled"}`,
		`{"disposition":"started","Disposition":"queued"}`,
	} {
		if r := PromptReceipt([]byte(raw), "raw-id"); r.State != driver.Unknown || r.AckID != "raw-id" {
			t.Errorf("ambiguous receipt %+v", r)
		}
	}
}
