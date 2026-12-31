package intentcli

import (
	"errors"
	"strings"
	"time"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

// befriend is the "互加为 Hyphae 好友" effect of a Confirmed session: both
// people approved the final confirmation, so each side, on seeing Confirmed,
// marks the peer a friend and keeps them as a contact. A blocked peer stays
// blocked. Running it again is a no-op.
var befriend = func(meHex, peerHex string) error {
	mePK, err := common.ParsePublicKey(meHex)
	if err != nil {
		return err
	}
	peerPK, err := common.ParsePublicKey(peerHex)
	if err != nil {
		return err
	}
	me, peer := common.EncodeNpub(mePK), common.EncodeNpub(peerPK)
	db, err := storage.OpenDB()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	blocked := false
	if _, err := storage.NewRelationStore(db).Update(me, peer, time.Now().Unix(),
		func(p storage.PeerRelation) (storage.PeerRelation, error) {
			blocked = p.Relation.State == contact.Blocked
			if !blocked {
				p.Relation.State = contact.Friend // counters and unblock mark stay
			}
			return p, nil
		}); err != nil {
		return err
	}
	if blocked {
		return nil // my block stands; no contact is added (not an error to retry)
	}
	ks, err := identity.LoadKeyStore()
	if err != nil {
		return err
	}
	for _, ct := range ks.Contacts {
		if ct.Npub == peer {
			return nil
		}
	}
	body := strings.TrimPrefix(peer, "npub1")
	for n := 8; n <= len(body); n += 4 {
		if _, taken := ks.Contacts["intent-"+body[:n]]; !taken {
			return identity.AddContact(ks, "intent-"+body[:n], peer)
		}
	}
	return errors.New("no free contact nickname")
}
