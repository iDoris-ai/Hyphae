package serve

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// Contacts hold no secret, so like the CLI these endpoints work while locked.

func (h *handler) contactList(w http.ResponseWriter, r *http.Request) {
	ks, err := identity.LoadKeyStore()
	if err != nil {
		reply(w)(nil, fmt.Errorf("failed to load keystore: %w", err))
		return
	}
	reply(w)(identity.ContactViews(ks), nil)
}

func (h *handler) contactAdd(w http.ResponseWriter, r *http.Request) {
	body := struct {
		Nickname string `json:"nickname"`
		Npub     string `json:"npub"`
		Role     string `json:"role"`
	}{Role: string(types.RoleHuman)}
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := identity.ValidateContactInput(body.Nickname, body.Npub); err != nil {
		reply(w)(nil, err)
		return
	}
	h.vault.withDisk(w, func(ks *types.KeyStore) {
		reply(w)(identity.AddContactData(ks, body.Nickname, body.Npub, types.Role(body.Role)))
	})
}

func (h *handler) contactRename(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Nickname string `json:"nickname"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	newName := strings.TrimSpace(body.Nickname)
	if newName == "" {
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "nickname is required")
		return
	}
	h.vault.withDisk(w, func(ks *types.KeyStore) {
		reply(w)(identity.RenameContactData(ks, r.PathValue("name"), newName))
	})
}

func (h *handler) contactRemove(w http.ResponseWriter, r *http.Request) {
	h.vault.withDisk(w, func(ks *types.KeyStore) {
		reply(w)(identity.RemoveContactData(ks, r.PathValue("name")))
	})
}
