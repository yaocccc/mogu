package toolview

import (
	"encoding/json"
	"math"
	"sync"
	"testing"
)

func TestFitsBoundaryAndConcurrency(t *testing.T) {
	payload := struct {
		Title string `json:"title"`
		HTML  string `json:"html"`
		UTF8  string `json:"utf8"`
	}{"exact-boundary", "<script>&</script>", "中文😀"}
	marshaled, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	n := len(marshaled)
	if fits(payload, n-1) || !fits(payload, n) || !fits(payload, n+1) || fits(payload, 0) || fits(payload, -1) || fits(math.NaN(), 1024) {
		t.Fatalf("unexpected fits boundary for encoded len=%d", n)
	}
	// Concurrent calls exercise fitEncoderPool under -race for both fit and reject paths.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				if !fits(payload, n) || fits(payload, n-1) {
					t.Error("inconsistent fits result")
					return
				}
			}
		})
	}
	wg.Wait()
}
