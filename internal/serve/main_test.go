package serve

import (
	"os"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

// Every case creates and unlocks keystores; at the production scrypt cost
// the package ran past go test's 10m timeout on shared CI runners.
func TestMain(m *testing.M) {
	identity.SetKDFCostForTests(1 << 10)
	os.Exit(m.Run())
}
