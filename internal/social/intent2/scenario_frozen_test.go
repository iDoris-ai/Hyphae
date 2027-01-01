package intent2

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
)

// #453 N5: a published (category, pv) dictionary is frozen. If this fails,
// do not update the hash: add the change under a new pv instead.
func TestPublishedDictionariesFrozen(t *testing.T) {
	for _, c := range []struct {
		category string
		pv       int
		sum      string
	}{
		{"meal", 1, "d241267d62f9525e41ac49e80a60c6fc7f930a6f3f6d3f83d19dd3142fae5dd7"},
		{"trade", 1, "79e06cacd69aee20aa0d2bcb465239d8b8d4fc485a6153ee0e8dfdbf2c7444ab"},
		{"date", 1, "d77a0f5903edaa310bf8e10d0c232ff3a60e0442ba4bf517227b8090e994068f"},
	} {
		sc, ok := Lookup(c.category, c.pv)
		if !ok {
			t.Fatalf("%s pv %d: not found", c.category, c.pv)
		}
		h := sha256.Sum256(fmt.Appendf(nil, "%#v", *sc)) // fmt sorts map keys
		if got := hex.EncodeToString(h[:]); got != c.sum {
			t.Errorf("%s pv %d dictionary changed (sha256 %s): bump pv instead", c.category, c.pv, got)
		}
	}
}
