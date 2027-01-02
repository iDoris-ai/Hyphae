package intentcli

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

// respond opens a session with a stranger: with the daily stranger quota used
// up it is refused before anything is stored or sent; a contact is exempt.
func TestRespondCountsTowardStrangerDailyLimit(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	// alice becomes someone else's identity: a stranger to bob.
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	aliceNpub := ks.Identities["alice"].Npub
	delete(ks.Identities, "alice")
	require.NoError(t, identity.SaveKeyStore(ks))
	bobNpub := ks.Identities["bob"].Npub

	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	store := storage.NewRelationStore(db)
	for i := 0; i < contact.DailyLimit; i++ {
		require.NoError(t, store.ReserveInitiation(bobNpub, fmt.Sprintf("p%d", i), fmt.Sprintf("s%d", i), false, nowFn()))
	}
	before := len(memEvents)
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	var ee *common.ExitError
	require.True(t, errors.As(err, &ee), err)
	require.Equal(t, common.ErrCodeStrangerDailyLimit, ee.Code)
	require.Len(t, memEvents, before, "nothing published")
	sessions, err := ListSessions(w.bob)
	require.NoError(t, err)
	require.Empty(t, sessions, "nothing stored")
	_, err = LoadRecord(w.bob, strings.Repeat("bb", 16))
	require.Error(t, err, "bob's record not stored")

	require.NoError(t, identity.AddContact(ks, "alice", aliceNpub))
	require.NoError(t, identity.SaveKeyStore(ks))
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err, "a contact is not a stranger")
	q, err := store.Quota(bobNpub, nowFn())
	require.NoError(t, err)
	require.Equal(t, contact.DailyLimit, q.Used)
}

// Only the side that opens a session counts: bob's respond to a stranger
// takes one slot, and alice receiving it takes none.
func TestOnlyTheResponderIsCounted(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	alice, bob := ks.Identities["alice"], ks.Identities["bob"]
	delete(ks.Identities, "alice") // strangers to each other from here on
	require.NoError(t, identity.SaveKeyStore(ks))

	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	store := storage.NewRelationStore(db)
	for i := 0; i < contact.DailyLimit-1; i++ {
		require.NoError(t, store.ReserveInitiation(bob.Npub, fmt.Sprintf("p%d", i), fmt.Sprintf("s%d", i), false, nowFn()))
	}
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err, "the tenth new stranger fits")
	q, err := store.Quota(bob.Npub, nowFn())
	require.NoError(t, err)
	require.Equal(t, contact.DailyLimit, q.Used)

	ks.Identities["alice"] = alice
	delete(ks.Identities, "bob")
	require.NoError(t, identity.SaveKeyStore(ks))
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.NotEmpty(t, out["sessions"], "alice opened the author-side session")
	q, err = store.Quota(alice.Npub, nowFn())
	require.NoError(t, err)
	require.Zero(t, q.Used, "receiving a respond is not opening a session")
}

// A blocked peer is refused before anything is stored, even my own identity.
func TestRespondToBlockedPeerStoresNothing(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = storage.NewRelationStore(db).Update(ks.Identities["bob"].Npub, ks.Identities["alice"].Npub, nowFn(),
		func(p storage.PeerRelation) (storage.PeerRelation, error) {
			p.Relation.State = contact.Blocked
			return p, nil
		})
	require.NoError(t, err)
	before := len(memEvents)
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	var ee *common.ExitError
	require.True(t, errors.As(err, &ee), err)
	require.Equal(t, common.ErrCodePeerBlocked, ee.Code)
	require.Len(t, memEvents, before, "nothing published")
	sessions, err := ListSessions(w.bob)
	require.NoError(t, err)
	require.Empty(t, sessions)
	_, err = LoadRecord(w.bob, strings.Repeat("bb", 16))
	require.Error(t, err, "bob's record not stored")
}

// My own other identity is no stranger: a full quota does not stop the respond.
func TestRespondToOwnIdentityIsExempt(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	bobNpub := ks.Identities["bob"].Npub
	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	store := storage.NewRelationStore(db)
	for i := 0; i < contact.DailyLimit; i++ {
		require.NoError(t, store.ReserveInitiation(bobNpub, fmt.Sprintf("p%d", i), fmt.Sprintf("s%d", i), false, nowFn()))
	}
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err)
	q, err := store.Quota(bobNpub, nowFn())
	require.NoError(t, err)
	require.Equal(t, contact.DailyLimit, q.Used)
}
