package serve

import (
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/messaging"
)

// The outbox holds signed events and has its own file lock, so like the CLI
// these endpoints need no unlocked keystore.

// queryBool reads ?name= as a boolean, false when absent.
func queryBool(w http.ResponseWriter, q url.Values, name string) (bool, bool) {
	s := q.Get(name)
	if s == "" {
		return false, true
	}
	b, err := strconv.ParseBool(s)
	if err != nil {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, name+" must be true or false")
		return false, false
	}
	return b, true
}

// outboxList is `storage outbox list [--failed-only]`.
func (h *handler) outboxList(w http.ResponseWriter, r *http.Request) {
	failedOnly, ok := queryBool(w, r.URL.Query(), "failed_only")
	if !ok {
		return
	}
	reply(w)(messaging.OutboxListData(failedOnly))
}

// outboxClear is `storage outbox clear --failed --yes [--min-failures]`;
// failed=true stands for --failed and is required like it.
func (h *handler) outboxClear(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	failed, ok := queryBool(w, q, "failed")
	if !ok {
		return
	}
	if !failed {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "failed=true is required")
		return
	}
	minFailures, ok := queryInt(w, q, "min_failures", 5, 1, math.MaxInt32)
	if !ok {
		return
	}
	reply(w)(messaging.OutboxClearData(int(minFailures)))
}
