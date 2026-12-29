package intentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// Guards of the send-order, consent and withdraw work that had no test: each
// test fails when its guard is removed.

// ---- decide.go: reloadAfterGate ----

// A log of the same length whose tail changed (an append that evicted at the
// log cap) is a change, even with the same proposal and views.
func TestReloadAfterGateComparesTheLogTail(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := func(at nostr.Timestamp) (nostr.Event, string) {
		b := `{"v":2,"type":"accept","intent":"` + card.ID.Hex() + `"}` // waits for a respond: no view or proposal moves
		return mustMessage(t, bob, alice.Public(), b, at), b
	}
	ev, b := body(now + 1)
	require.NoError(t, AppendEvent(alice, key, ev, []byte(b), int64(now+1)))
	f, s, err := loadSessionState(alice, key)
	require.NoError(t, err)
	_, err = reloadAfterGate(alice, key, s, f.Log)
	require.NoError(t, err, "nothing moved")
	other, ob := body(now + 2)
	shown := append([]LogEntry(nil), f.Log...)
	shown[0] = entry(t, other, ob, now+2)
	_, err = reloadAfterGate(alice, key, s, shown)
	require.ErrorContains(t, err, "the session changed while waiting")
}

// ---- session_store.go: Replay, SaveSession, appendEvent ----

// Replay never folds earlier than intent_observed_at: the card was checked
// then, so a clock that went back does not make it too early now.
func TestReplayFoldsNoEarlierThanObservedAt(t *testing.T) {
	alice, _, _, key, now := sessionFixture(t)
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	s, err := Replay(f, int64(now)-2*social.MaxClockSkew)
	require.NoError(t, err)
	require.Equal(t, intent2.Open, s.State())
}

// SaveSession keeps the stored consent snapshot: only SaveConsent writes it.
func TestSaveSessionKeepsConsent(t *testing.T) {
	alice, _, _, key, _ := sessionFixture(t)
	require.NoError(t, SaveConsent(alice, key, json.RawMessage(`{"terms":{}}`)))
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	f.Consent = json.RawMessage(`{"forged":true}`)
	require.NoError(t, SaveSession(alice, f))
	f, err = LoadSession(alice, key)
	require.NoError(t, err)
	require.JSONEq(t, `{"terms":{}}`, string(f.Consent))
}

// AppendOwn takes only my own messages, even between the session's parties.
func TestAppendOwnRefusesThepeersMessage(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	b := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	ev := mustMessage(t, bob, alice.Public(), b, now+1)
	err := AppendOwn(alice, key, ev, []byte(b), int64(now+1), nil)
	require.ErrorContains(t, err, "AppendOwn takes only my own messages")
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	require.Empty(t, f.Log)
}

// A full log never drops a pending message of mine, the only copy there is,
// even when an earlier message of mine arrives and would push it out.
func TestFullLogKeepsAPendingMessage(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	defer func(n int) { maxLog = n }(maxLog)
	maxLog = 1
	acc := `{"v":2,"type":"accept","intent":"` + card.ID.Hex() + `"}`
	pending := entry(t, mustMessage(t, alice, bob.Public(), acc, now+5), acc, now+5)
	pending.Pending = true
	require.NoError(t, update(alice, func(st *identityState) error {
		f := st.Sessions[sessionName(key)]
		f.Log = append(f.Log, pending)
		st.Sessions[sessionName(key)] = f
		return nil
	}))
	early := mustMessage(t, alice, bob.Public(), acc, now+1)
	require.ErrorContains(t, AppendEvent(alice, key, early, []byte(acc), int64(now+6)), "session log is full")
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	require.Len(t, f.Log, 1)
	require.True(t, f.Log[0].Pending)
}

// ---- decide.go: autoConfirmBlock ----

// A danger or block warning stops the pre-approved confirm even when the
// consent snapshot still holds (it was taken with the same warning shown).
func TestAutoConfirmBlockOnABlockWarning(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice, bob := nostr.Generate(), nostr.Generate()
	now := time.Now().Unix()
	iid := strings.Repeat("a1", 16)
	raw := strings.Replace(fmt.Sprintf(dateRecord, iid, alice.Public().Hex(), now-100, now+86400, "m"),
		`"friends_only":false`, `"friends_only":true`, 1)
	rec, err := intent2.ParseRecord([]byte(raw))
	require.NoError(t, err)
	body := fmt.Sprintf(`{"v":2,"type":"intent","category":"date","pv":1,"summary":"s","expires_at":%d,"offer":{"seek":"partner"},"via":"agent"}`, now+86400)
	card, err := BuildCard(alice.Hex(), iid, []byte(body), "date", now+86400, nostr.Timestamp(now-10))
	require.NoError(t, err)
	rawCard, _ := json.Marshal(card)
	f := SessionFile{Intent: rawCard, IntentObservedAt: now, Side: 0, Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
	sess, err := Replay(f, now)
	require.NoError(t, err)
	f.Consent = consentSnapshot(rec, f, sess, termsOf(f, sess, scenarioOf(rec)))
	require.True(t, consentHolds(rec, f, sess))
	require.Equal(t, "a danger or block warning", autoConfirmBlock(rec, f, sess))
}

// ---- actions.go: withdraw; session_cmd.go: republish ----

// A withdraw logged by an earlier run but on no relay yet makes the session
// look over; withdraw reports it and keeps the card up instead.
func TestWithdrawReportsAPendingClosingMessage(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	respondBob(t, w, intentID)
	publishFn = func(ctx context.Context, relays []string, ev nostr.Event) ([]string, error) {
		if ev.Tags.Find("p") != nil {
			return nil, errors.New("relay down")
		}
		return memPublish(ctx, relays, ev)
	}
	for run := range 2 { // the first run logs the withdraw, the second finds it pending
		out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
		require.Error(t, err, run)
		require.Empty(t, out["card_tombstone"])
	}
	_, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.ErrorContains(t, err, "my closing message is logged but on no relay yet")
}

// republish sends only pending messages that still count: one that no longer
// counts was never sent and must not be.
func TestRepublishSkipsAMessageThatNoLongerCounts(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	acc := `{"v":2,"type":"accept","intent":"` + card.ID.Hex() + `"}` // before any respond: never counts
	pending := entry(t, mustMessage(t, alice, bob.Public(), acc, now+1), acc, now+1)
	pending.Pending = true
	require.NoError(t, update(alice, func(st *identityState) error {
		f := st.Sessions[sessionName(key)]
		f.Log = append(f.Log, pending)
		st.Sessions[sessionName(key)] = f
		return nil
	}))
	published := 0
	old := publishFn
	t.Cleanup(func() { publishFn = old })
	publishFn = func(_ context.Context, relays []string, _ nostr.Event) ([]string, error) {
		published++
		return relays, nil
	}
	e := &env{meHex: alice.Public().Hex(), skHex: alice.Hex(), sk: alice, relays: []string{"ws://x"}}
	sent, err := e.republish(context.Background(), key)
	require.NoError(t, err)
	require.Empty(t, sent)
	require.Zero(t, published)
}

// An unreadable pending entry is reported, not silently skipped (a readable
// pending one makes republish look at the log at all).
func TestRepublishReportsAnUnreadablePendingEntry(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	acc := `{"v":2,"type":"accept","intent":"` + card.ID.Hex() + `"}`
	readable := entry(t, mustMessage(t, alice, bob.Public(), acc, now+1), acc, now+1)
	readable.Pending = true
	require.NoError(t, update(alice, func(st *identityState) error {
		f := st.Sessions[sessionName(key)]
		f.Log = append(f.Log, readable, LogEntry{Event: json.RawMessage(`1`), Plain: json.RawMessage(`{}`), ObservedAt: 1, Pending: true})
		st.Sessions[sessionName(key)] = f
		return nil
	}))
	e := &env{meHex: alice.Public().Hex(), skHex: alice.Hex(), sk: alice, relays: []string{"ws://x"}}
	_, err := e.republish(context.Background(), key)
	require.ErrorContains(t, err, "a pending message is unreadable")
}
