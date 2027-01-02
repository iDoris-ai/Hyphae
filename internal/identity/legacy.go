package identity

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/iDoris-ai/hyphae/internal/audit"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// LegacyImportView reports what MergeKeyStore added and what it skipped
// because this keystore already holds the same key or contact.
type LegacyImportView struct {
	Identities        []string `json:"identities"`
	SkippedIdentities []string `json:"skipped_identities"`
	Contacts          []string `json:"contacts"`
	SkippedContacts   []string `json:"skipped_contacts"`
}

// OpenLegacyKeyStore parses another data directory's keystore.json and, when
// it is encrypted, unlocks it with password. Nothing is written anywhere.
func OpenLegacyKeyStore(data []byte, password string) (*types.KeyStore, error) {
	old := &types.KeyStore{}
	if err := json.Unmarshal(data, old); err != nil {
		return nil, common.NewExitError(common.ErrCodeUser, errors.New("the old keystore.json is not a valid keystore"))
	}
	if !old.Encrypted {
		return old, nil
	}
	if password == "" || unlockKeyStoreMemory(old, password) != nil {
		// Not auth_error: over HTTP that means a bad bearer token.
		return nil, common.NewExitError(common.ErrCodeBadBackupPassword, errors.New("the old keystore is encrypted; send the password that unlocks it"))
	}
	return old, nil
}

// legacyKeys decrypts and checks every identity of an unlocked old keystore,
// returning its plaintext nsec by nickname.
func legacyKeys(old *types.KeyStore) (map[string]string, error) {
	bad := func(nick, why string) error {
		return common.NewExitError(common.ErrCodeInvalidKey, fmt.Errorf("old identity '%s': %s", nick, why))
	}
	keys := map[string]string{}
	for nick, id := range old.Identities {
		if id == nil || id.Nickname != nick || ValidateNickname(nick) != nil {
			return nil, bad(nick, "invalid nickname")
		}
		nsec := id.Nsec
		if old.Encrypted {
			var err error
			if nsec, err = decryptWithKey(id.Nsec, *old.MasterKey); err != nil {
				return nil, bad(nick, "the key does not decrypt")
			}
		}
		sk, err := common.ParseSecretKey(nsec)
		if err != nil || !secretKeyInRange(sk) || common.EncodeNpub(sk.Public()) != id.Npub {
			return nil, bad(nick, "the key is invalid or does not match its npub")
		}
		keys[nick] = common.EncodeNsec(sk)
	}
	return keys, nil
}

// MergeKeyStore adds the old keystore's identities and contacts to the
// unlocked ks in one write, re-encrypting keys under ks's password. An entry
// this keystore already holds (same nickname and npub, or the same key under
// another nickname) is skipped; a nickname taken by a different key or
// contact fails with nickname_exists and nothing is written. The default
// identity is adopted only when ks has none.
func MergeKeyStore(ks, old *types.KeyStore) (LegacyImportView, error) {
	keys, err := legacyKeys(old)
	if err != nil {
		return LegacyImportView{}, err
	}
	var view LegacyImportView
	apply := func(fresh *types.KeyStore) error {
		view = LegacyImportView{Identities: []string{}, SkippedIdentities: []string{}, Contacts: []string{}, SkippedContacts: []string{}}
		if fresh.Encrypted && fresh.MasterKey == nil {
			return common.NewExitError(common.ErrCodeKeystoreLocked, errors.New("keystore is locked"))
		}
		held := map[string]bool{}
		for _, id := range fresh.Identities {
			held[id.Npub] = true
		}
		for _, nick := range slices.Sorted(maps.Keys(keys)) {
			id := old.Identities[nick]
			npub := id.Npub
			if cur, ok := fresh.Identities[nick]; ok && cur.Npub != npub {
				return common.NewExitError(common.ErrCodeNicknameExists, fmt.Errorf("identity '%s' already exists with another key", nick))
			}
			if held[npub] {
				view.SkippedIdentities = append(view.SkippedIdentities, nick)
				continue
			}
			nsec := keys[nick]
			if fresh.Encrypted {
				var err error
				if nsec, err = encryptWithKey(nsec, *fresh.MasterKey); err != nil {
					return fmt.Errorf("failed to encrypt nsec: %w", err)
				}
			}
			fresh.Identities[nick] = &types.Identity{Nickname: nick, Npub: npub, Nsec: nsec, Created: id.Created}
			held[npub] = true
			view.Identities = append(view.Identities, nick)
		}
		if od, cur := old.Identities[old.DefaultIdentity], fresh.Identities[old.DefaultIdentity]; fresh.DefaultIdentity == "" && od != nil && cur != nil && cur.Npub == od.Npub {
			fresh.DefaultIdentity = old.DefaultIdentity
		}
		for _, nick := range slices.Sorted(maps.Keys(old.Contacts)) {
			c := old.Contacts[nick]
			if c == nil || c.Nickname != nick || ValidateContactInput(nick, c.Npub) != nil || (c.Role != "" && !c.Role.IsValid()) {
				return common.NewExitError(common.ErrCodeUser, fmt.Errorf("old contact '%s' is invalid", nick))
			}
			pk, _ := common.ParsePublicKey(c.Npub)
			npub := common.EncodeNpub(pk)
			if cur, ok := fresh.Contacts[nick]; ok {
				if cur.Npub != npub {
					return common.NewExitError(common.ErrCodeNicknameExists, fmt.Errorf("contact '%s' already exists with another npub", nick))
				}
				view.SkippedContacts = append(view.SkippedContacts, nick)
				continue
			}
			fresh.Contacts[nick] = &types.Contact{Nickname: nick, Npub: npub, AddedAt: c.AddedAt, Role: c.Role}
			view.Contacts = append(view.Contacts, nick)
		}
		return nil
	}
	if err := runKeyStoreTransaction(ks, apply); err != nil {
		return LegacyImportView{}, err
	}
	for _, nick := range view.Identities {
		if err := audit.LogAction(nick, audit.ActionIdentityCreated, map[string]any{"npub": ks.Identities[nick].Npub, "imported": true}); err != nil {
			fmt.Fprintf(os.Stderr, "warning: audit log failed: %v\n", err)
		}
	}
	return view, nil
}
