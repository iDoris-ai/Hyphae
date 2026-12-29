package intentcli

import (
	"context"
	"fmt"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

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
