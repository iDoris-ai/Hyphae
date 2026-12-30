package serve

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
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
// is above ?after= (and below ?before= when given), oldest first; with
// ?order=desc the newest of them, newest first. next_after is the highest seq
// returned, or after itself when the page is empty; to page older with desc,
// pass the lowest seq returned as before. It reads the disk, so works while
// locked.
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
	before, ok := queryInt(w, q, "before", 0, 1, 1<<62) // 0: absent, no upper bound
	if !ok {
		return
	}
	order := q.Get("order")
	if order != "" && order != "asc" && order != "desc" {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "order must be asc or desc")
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
	msgs, err := store.GetInboxPage(me.Npub, after, before, order == "desc", int(limit))
	if err != nil {
		reply(w)(nil, err)
		return
	}
	page := inboxPage{Messages: msgs, NextAfter: after}
	for _, m := range msgs {
		page.NextAfter = max(page.NextAfter, m.Seq)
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

// configuredRelays is common.ResolveRelays without a --relay flag.
func configuredRelays() ([]string, error) {
	r, err := relayconfig.New()
	if err != nil {
		return nil, err
	}
	res, err := r.Resolve(nil)
	if err != nil {
		return nil, common.NewExitError(common.ErrCodeOther, fmt.Errorf("relay configuration: %w", err))
	}
	return res.Relays, nil
}

// send is `agent msg`. It needs the secret key (423 while locked) but runs on
// a copy of the keystore, so the relay publish (up to 5 s per relay) does not
// hold up other requests.
func (h *handler) send(w http.ResponseWriter, r *http.Request) {
	var body struct {
		To       string `json:"to"`
		Content  string `json:"content"`
		Encrypt  *bool  `json:"encrypt"`
		Identity string `json:"identity"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	switch {
	case strings.TrimSpace(body.To) == "":
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "recipient is required")
		return
	case body.Content == "":
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "message content is required")
		return
	}
	ks := h.vault.unlockedCopy(w)
	if ks == nil {
		return
	}
	encrypt := body.Encrypt == nil || *body.Encrypt
	reply(w)(messaging.SendAgentMessage(r.Context(), ks, body.Identity, body.To, body.Content, encrypt, configuredRelays))
}
