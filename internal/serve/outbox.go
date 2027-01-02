package serve

import (
	"cmp"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"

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

// fromBrowser reports a request a web page sent. Such a page can send a
// simple GET or POST without a CORS preflight, so bodiless endpoints with an
// effect refuse it.
func fromBrowser(r *http.Request) bool {
	return r.Header.Get("Origin") != "" || cmp.Or(r.Header.Get("Sec-Fetch-Site"), "none") != "none"
}

// outboxRetry is `storage outbox retry --id {event_id}` with the CLI's
// default 5 s per relay; an entry without relays uses the configured ones.
func (h *handler) outboxRetry(w http.ResponseWriter, r *http.Request) {
	if fromBrowser(r) {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "outbox retry does not accept browser requests")
		return
	}
	reply(w)(messaging.OutboxRetryData(r.Context(), r.PathValue("event_id"), 5*time.Second, configuredRelays))
}
