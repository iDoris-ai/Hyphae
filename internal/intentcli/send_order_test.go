package intentcli

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func envFor(sk nostr.SecretKey) *env {
	return &env{meHex: sk.Public().Hex(), skHex: sk.Hex(), sk: sk, relays: []string{relayArg}}
}

// pendingOf returns whether the log holds id and whether that entry is pending.
func pendingOf(t *testing.T, sk nostr.SecretKey, key intent2.Key, id string) (found, pending bool) {
	t.Helper()
	f, err := LoadSession(sk, key)
	require.NoError(t, err)
	for _, ent := range f.Log {
		if have, err := rawEventID(ent.Event); err == nil && have == id {
			return true, ent.Pending
		}
	}
	return false, false
}

func memLen() int {
	memMu.Lock()
	defer memMu.Unlock()
	return len(memEvents)
}

// Two processes of alice act on one Matched session: the first declines, the
// second had loaded the session before that and now tries to confirm. The
// second must be refused, with nothing logged or published.
func TestSecondProcessCannotConfirmAfterMyDecline(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToMatched(t, w)
	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	f, stale, err := loadSessionState(w.alice, key) // process 2 decided on this
	require.NoError(t, err)
	require.Equal(t, intent2.Matched, stale.State())

	_, err = runIntent(t, addRelay("decline", session, "--as", "alice", "--code", "human")...)
	require.NoError(t, err)
	before, logBefore := memLen(), logLen(w.alice, key)

	_, _, err = envFor(w.alice).send(context.Background(), key, stale, f.Peer, confirmBody(key.Intent, stale.MatchedProposal()))
	require.ErrorIs(t, err, ErrSessionChanged)
	require.Equal(t, before, memLen(), "no confirm reached a relay")
	require.Equal(t, logBefore, logLen(w.alice, key), "no confirm was logged")
	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	require.Equal(t, intent2.Declined, s.State())
}

// A message that would not count in the stored log is refused even when no
// message was added meanwhile (here: a stale proposal id).
func TestAppendOwnRefusesAMessageThatWouldNotCount(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToMatched(t, w)
	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	body := []byte(fmt.Sprintf(`{"v":2,"type":"confirm","intent":%q,"proposal":%q}`, key.Intent, nostr.ID{1}.Hex()))
	ev, err := BuildMessage(w.alice.Hex(), w.bob.Public(), body, nostr.Now())
	require.NoError(t, err)
	err = AppendOwn(w.alice, key, *ev, body, time.Now().Unix(), s.AppliedIDs())
	require.ErrorIs(t, err, ErrWouldNotCount)
}

// The log holds my message, pending, before any relay is asked to take it. A
// failed publish leaves it there; the next sync publishes it again and clears
// pending, and the peer then folds it.
func TestLogBeforePublishAndSyncRepublishes(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	before := memLen()

	var sentID string
	loggedFirst := false
	publishFn = func(_ context.Context, _ []string, ev nostr.Event) ([]string, error) {
		sentID = ev.ID.Hex()
		found, pending := pendingOf(t, w.alice, key, sentID)
		loggedFirst = found && pending
		return nil, errors.New("all relays down")
	}
	_, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond")...)
	require.ErrorContains(t, err, "is logged but no relay took it")
	require.True(t, loggedFirst, "the disclose was logged as pending before the publish was tried")
	require.Equal(t, before, memLen())
	found, pending := pendingOf(t, w.alice, key, sentID)
	require.True(t, found && pending, "a failed publish keeps the message, pending")

	publishFn = memPublish
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, []any{sentID}, out["republished"])
	found, pending = pendingOf(t, w.alice, key, sentID)
	require.True(t, found && !pending)
	memMu.Lock()
	require.Equal(t, sentID, memEvents[len(memEvents)-1].ID.Hex())
	memMu.Unlock()
	again, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, again["republished"], "published once")

	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	_, s, err := loadSessionState(w.bob, key)
	require.NoError(t, err)
	require.Contains(t, s.View(0), "cond")
}

// A successful publish clears pending; a relay copy of a pending message of
// mine (published, then a crash before MarkPublished) clears it too.
func TestRelayCopyClearsPending(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	out, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond")...)
	require.NoError(t, err)
	id := out["message"].(string)
	found, pending := pendingOf(t, w.alice, key, id)
	require.True(t, found && !pending)

	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	body := []byte(fmt.Sprintf(`{"v":2,"type":"decline","intent":%q,"code":"busy"}`, intentID))
	ev, err := BuildMessage(w.alice.Hex(), w.bob.Public(), body, nostr.Now())
	require.NoError(t, err)
	require.NoError(t, AppendOwn(w.alice, key, *ev, body, time.Now().Unix(), s.AppliedIDs()))
	_, err = memPublish(context.Background(), []string{relayArg}, *ev) // published; crash before MarkPublished
	require.NoError(t, err)
	before := memLen()
	sync, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, sync["republished"], "the relay copy proved it was published")
	require.Equal(t, before, memLen())
	found, pending = pendingOf(t, w.alice, key, ev.ID.Hex())
	require.True(t, found && !pending)
}

func failPublish(context.Context, []string, nostr.Event) ([]string, error) {
	return nil, errors.New("all relays down")
}

// My confirm is logged but on no relay; the peer's confirm then makes my fold
// Confirmed. sync must not reveal until my confirm is out: the peer would get
// my contact while its own fold still waits for that confirm.
func TestRevealWaitsForMyPendingConfirm(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToMatched(t, w)
	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("confirm", session, "--as", "bob")...)
	require.NoError(t, err)
	publishFn = failPublish
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.ErrorContains(t, err, "is logged but no relay took it")

	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.NotEmpty(t, out["errors"])
	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	require.Equal(t, intent2.Confirmed, s.State())
	require.Nil(t, s.Revealed(0), "no reveal was even logged")

	publishFn = memPublish
	out, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Len(t, out["republished"], 1)
	require.Len(t, out["revealed"], 1, "the reveal follows once the confirm is out")
}

// A pending message to a peer blocked since is not republished.
func TestRepublishSkipsABlockedPeer(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	publishFn = failPublish
	out, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond")...)
	require.Error(t, err)
	require.Nil(t, out)
	publishFn = memPublish
	setRelation(t, w.alice.Public(), w.bob.Public(), contact.Blocked)
	before := memLen()
	out, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, out["republished"])
	require.Contains(t, fmt.Sprint(out["errors"]), "blocked")
	require.Equal(t, before, memLen())
	f, err := LoadSession(w.alice, key)
	require.NoError(t, err)
	require.True(t, hasPending(f, nil), "still pending")
}

// A withdraw whose publish failed is logged, so a rerun sees the session over:
// it must send the logged withdraw before it takes the card down.
func TestWithdrawRerunSendsTheLoggedWithdrawFirst(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	publishFn = failPublish
	_, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.Error(t, err)
	f, err := LoadSession(w.alice, key)
	require.NoError(t, err)
	require.True(t, hasPending(f, nil))

	publishFn = memPublish
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	require.NotEmpty(t, out["card_tombstone"])
	f, err = LoadSession(w.alice, key)
	require.NoError(t, err)
	require.False(t, hasPending(f, nil), "the logged withdraw went out")
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	_, s, err := loadSessionState(w.bob, key)
	require.NoError(t, err)
	require.Equal(t, intent2.Withdrawn, s.State())
}
