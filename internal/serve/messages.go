package serve

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

// maxListLimit bounds ?limit= on the message lists.
const maxListLimit = 200

// queryInt reads ?name= as an integer in [lo, hi], def when absent.
func queryInt(w http.ResponseWriter, q url.Values, name string, def, lo, hi int64) (int64, bool) {
	s := q.Get(name)
	if s == "" {
		return def, true
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < lo || n > hi {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, fmt.Sprintf("%s must be an integer from %d to %d", name, lo, hi))
		return 0, false
	}
	return n, true
}

type inboxPage struct {
	Messages  []storage.SeqMessage `json:"messages"`
	NextAfter int64                `json:"next_after"`
}

// inbox is `history inbox` with a cursor: messages to the identity whose seq
// is above ?after=, oldest first. next_after is the last seq returned, or
// after itself when nothing is newer. It reads the disk, so works while locked.
func (h *handler) inbox(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := queryInt(w, q, "limit", 20, 1, maxListLimit)
	if !ok {
		return
	}
	after, ok := queryInt(w, q, "after", 0, 0, 1<<62)
	if !ok {
		return
	}
	ks, err := identity.LoadKeyStore()
	if err != nil {
		reply(w)(nil, fmt.Errorf("failed to load keystore: %w", err))
		return
	}
	me, err := identity.GetIdentity(ks, q.Get("identity"))
	if err != nil {
		reply(w)(nil, err)
		return
	}
	store, err := messaging.GetStore()
	if err != nil {
		reply(w)(nil, fmt.Errorf("failed to initialize storage: %w", err))
		return
	}
	msgs, err := store.GetInboxAfter(me.Npub, after, int(limit))
	if err != nil {
		reply(w)(nil, err)
		return
	}
	page := inboxPage{Messages: msgs, NextAfter: after}
	if len(msgs) > 0 {
		page.NextAfter = msgs[len(msgs)-1].Seq
	}
	reply(w)(page, nil)
}

// conversation is `history conversation --with`, newest first.
func (h *handler) conversation(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("with") == "" {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "with is required")
		return
	}
	limit, ok := queryInt(w, q, "limit", 50, 1, maxListLimit)
	if !ok {
		return
	}
	ks, err := identity.LoadKeyStore()
	if err != nil {
		reply(w)(nil, fmt.Errorf("failed to load keystore: %w", err))
		return
	}
	reply(w)(messaging.ConversationData(ks, q.Get("identity"), q.Get("with"), int(limit)))
}
