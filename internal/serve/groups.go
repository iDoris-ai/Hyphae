package serve

import (
	"cmp"
	"fmt"
	"net/http"
	"strconv"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/groupchat"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// Group reads need only the identity's public key, so they work while the
// keystore is locked. Each reads the keystore from disk and opens its own
// database handle, like a CLI process, so reads run concurrently.

func diskKeys() (*types.KeyStore, error) {
	ks, err := identity.LoadKeyStore()
	if err != nil {
		return nil, fmt.Errorf("failed to load keystore: %w", err)
	}
	return ks, nil
}

func (h *handler) groupList(w http.ResponseWriter, r *http.Request) {
	reply(w)(groupchat.List(diskKeys, r.URL.Query().Get("identity")))
}

func (h *handler) groupMembers(w http.ResponseWriter, r *http.Request) {
	reply(w)(groupchat.Members(diskKeys, r.URL.Query().Get("identity"), r.PathValue("id")))
}

func (h *handler) groupInvites(w http.ResponseWriter, r *http.Request) {
	reply(w)(groupchat.Invites(diskKeys, r.URL.Query().Get("identity"), r.PathValue("id")))
}

// maxHistoryLimit caps a group history page, like the inbox page size.
const maxHistoryLimit = 200

// groupHistory pages with ?limit= (default 20, at least 1 like the CLI, at
// most maxHistoryLimit) and at most one of ?before_id= and ?after_id=.
func (h *handler) groupHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := strconv.Atoi(cmp.Or(q.Get("limit"), strconv.Itoa(groupchat.DefaultHistoryLimit)))
	if err != nil {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "limit must be an integer")
		return
	}
	if limit > maxHistoryLimit {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, fmt.Sprintf("limit must be at most %d", maxHistoryLimit))
		return
	}
	reply(w)(groupchat.History(diskKeys, q.Get("identity"), r.PathValue("id"), limit, q.Get("before_id"), q.Get("after_id")))
}

// groupStatus needs ?logical_id=, the send it reports on (the CLI's
// required --logical-id).
func (h *handler) groupStatus(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	reply(w)(groupchat.Status(diskKeys, q.Get("identity"), r.PathValue("id"), q.Get("logical_id")))
}
