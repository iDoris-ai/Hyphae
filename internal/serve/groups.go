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

// Group writes sign with the identity's secret key, so they need the unlocked
// keystore (423 while locked) and run one at a time under the vault lock.
func (h *handler) withGroupKeys(w http.ResponseWriter, fn func(load groupchat.KeyLoader)) {
	h.vault.withUnlocked(w, func(ks *types.KeyStore, _ string) {
		fn(func() (*types.KeyStore, error) { return ks, nil })
	})
}

// groupCreate needs a name and at least one invitee npub, like the CLI's
// required --name and --invitee.
func (h *handler) groupCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name     string   `json:"name"`
		Invitees []string `json:"invitees"`
		Identity string   `json:"identity"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == "" || len(body.Invitees) == 0 {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "name and at least one invitee are required")
		return
	}
	h.withGroupKeys(w, func(load groupchat.KeyLoader) {
		reply(w)(groupchat.Create(load, body.Identity, body.Name, body.Invitees))
	})
}

// groupSend queues body; logical_id is generated when empty and max_retries
// defaults to the CLI's 10 (at least 1). A partial fanout answers 500
// other_error with the report in data, like the CLI.
func (h *handler) groupSend(w http.ResponseWriter, r *http.Request) {
	body := struct {
		Body       string `json:"body"`
		LogicalID  string `json:"logical_id"`
		MaxRetries int    `json:"max_retries"`
		Identity   string `json:"identity"`
	}{MaxRetries: groupchat.DefaultSendMaxRetries}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Body == "" {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "body is required")
		return
	}
	if body.MaxRetries < 1 { // the CLI lets the fanout refuse it as other_error
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "max_retries must be at least 1")
		return
	}
	h.withGroupKeys(w, func(load groupchat.KeyLoader) {
		reply(w)(groupchat.Send(load, body.Identity, r.PathValue("id"), body.Body, body.LogicalID, body.MaxRetries))
	})
}

// groupRetry requeues one failed recipient of logical_id, or all of them.
func (h *handler) groupRetry(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LogicalID string `json:"logical_id"`
		Recipient string `json:"recipient"`
		Identity  string `json:"identity"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	h.withGroupKeys(w, func(load groupchat.KeyLoader) {
		reply(w)(groupchat.Retry(load, body.Identity, r.PathValue("id"), body.LogicalID, body.Recipient))
	})
}

// inviteAccept takes a JSON body, {} for the default identity, so a web page
// cannot post it without a CORS preflight.
func (h *handler) inviteAccept(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identity string `json:"identity"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	h.withGroupKeys(w, func(load groupchat.KeyLoader) {
		reply(w)(groupchat.Accept(load, body.Identity, r.PathValue("invite_id")))
	})
}
