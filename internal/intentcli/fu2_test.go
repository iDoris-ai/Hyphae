package intentcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// A disclose the peer makes after my gated accept changes what I approved:
// the date auto-confirm must not go out, and sync asks for a manual confirm.
func TestDateAutoConfirmNeedsUnchangedConsent(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	dir := t.TempDir()
	af, bf := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	bobRec := strings.Replace(fmt.Sprintf(dateRecord, strings.Repeat("b1", 16), w.bobHex, now-100, now+86400, "f"),
		`"age_band"`, `"smoke":{"val":"no","tier":"match_only","reveal":"r1","src":"said"},"age_band"`, 1)
	require.NoError(t, os.WriteFile(af, []byte(fmt.Sprintf(dateRecord, strings.Repeat("a1", 16), w.aliceHex, now-100, now+86400, "m")), 0600))
	require.NoError(t, os.WriteFile(bf, []byte(bobRec), 0600))
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", af)...)
	require.NoError(t, err)
	resp, err := runIntent(t, addRelay("respond", pub["intent"].(string), "--as", "bob", "--file", bf, "--fields", "gender,age_band")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	for _, step := range [][]string{
		{"sync", "--as", "alice"}, {"disclose", session, "--as", "alice", "--fields", "gender,age_band"},
		{"sync", "--as", "bob"}, {"accept", session, "--as", "bob"},
		{"sync", "--as", "alice"}, {"accept", session, "--as", "alice"},
		{"sync", "--as", "bob"}, {"disclose", session, "--as", "bob", "--fields", "smoke"},
	} {
		gateLines = []string{"yes"}
		_, err = runIntent(t, addRelay(step...)...)
		require.NoError(t, err, step)
	}
	syncA, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, syncA["confirmed"], "bob's view changed after alice's accept")
	require.Equal(t, []any{session + ": what was shown at accept has changed"}, syncA["confirm_needed"])
	show, err := runIntent(t, addRelay("show", session, "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, false, show["pre_approved"])
}

// mandate.peers counts concurrent sessions: a declined one frees its slot.
func TestPeersCountOnlyLiveSessions(t *testing.T) {
	w := setupWorld(t, "accept")
	rec := strings.Replace(w.aliceRecord, `"peers": 5`, `"peers": 1`, 1)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	_, err := runIntent(t, addRelay("decline", session, "--as", "bob", "--code", "human")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)

	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	_, err = identity.CreateIdentity(ks, "carol")
	require.NoError(t, err)
	require.NoError(t, identity.SaveKeyStore(ks))
	carol, err := identity.GetSecretKey(ks, "carol")
	require.NoError(t, err)
	cf := filepath.Join(t.TempDir(), "carol.json")
	carolRec := strings.Replace(strings.Replace(w.bobRecord, w.bobHex, carol.Public().Hex(), 1), strings.Repeat("bb", 16), strings.Repeat("cc", 16), 1)
	require.NoError(t, os.WriteFile(cf, []byte(carolRec), 0600))
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "carol", "--file", cf, "--fields", "method")...)
	require.NoError(t, err)
	require.Equal(t, false, resp["author_confirmed"])
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, out["skipped"], "bob's declined session no longer holds the only slot")
	sessions, err := ListSessions(w.alice)
	require.NoError(t, err)
	require.Len(t, sessions, 2)
}

func TestRevealSetsRevealedSent(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToProposing(t, w)
	for _, step := range [][]string{
		{"propose", session, "--as", "alice", "--set", "price=420000", "--accept"},
		{"sync", "--as", "bob"}, {"accept", session, "--as", "bob"}, {"sync", "--as", "alice"},
		{"confirm", session, "--as", "bob"}, {"sync", "--as", "alice"}, {"confirm", session, "--as", "alice"},
	} {
		gateLines = []string{"yes"}
		_, err := runIntent(t, addRelay(step...)...)
		require.NoError(t, err, step)
	}
	f, err := LoadSession(w.alice, intent2.Key{Intent: session[:64], Responder: w.bobHex})
	require.NoError(t, err)
	require.True(t, f.RevealedSent)
}

// Withdrawing every session takes the public card down with a tombstone.
func TestWithdrawTakesTheCardDown(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	respondBob(t, w, intentID)
	find, err := runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	require.Len(t, find["cards"], 1)
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	require.NotEmpty(t, out["card_tombstone"])
	find, err = runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	require.Empty(t, find["cards"], "the newer tombstone replaces the card")
	_, err = runIntent(t, addRelay("respond", out["card_tombstone"].(string), "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.ErrorContains(t, err, "not a live")
}

// A relay that did not answer may hold an unsynced respond: the card stays up.
func TestWithdrawKeepsTheCardWhenTheFetchWasPartial(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	fetchFn = func(ctx context.Context, r []string, f nostr.Filter, d time.Duration) ([]nostr.Event, []string) {
		evs, _ := memFetch(ctx, r, f, d)
		return evs, []string{"ws://down.local"}
	}
	_, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.Error(t, err)
	fetchFn = memFetch
	find, err := runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	require.Len(t, find["cards"], 1)
}

// A real card must outlive the tombstone window, or readers drop it.
func TestPublishRefusesTombstoneShortCard(t *testing.T) {
	w := setupWorld(t, "accept")
	parsed, err := intent2.ParseRecord([]byte(w.aliceRecord))
	require.NoError(t, err)
	now := time.Now().Unix() // one clock for the record and the command
	defer func(f func() int64) { nowFn = f }(nowFn)
	nowFn = func() int64 { return now }
	rec := strings.ReplaceAll(w.aliceRecord, fmt.Sprint(parsed.ExpiresAt), fmt.Sprint(now+30))
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.ErrorContains(t, err, "more than 60s")
}

// A respond to the ORIGINAL card id after withdraw: refused by the responder
// when its relay has the tombstone, and by the author when it does not.
func TestRespondAfterWithdrawRefused(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.ErrorContains(t, err, "withdrawn")

	memMu.Lock() // a relay that missed the tombstone still has only the old card
	memEvents = slices.DeleteFunc(memEvents, func(ev nostr.Event) bool { return ev.ID.Hex() == out["card_tombstone"] })
	memMu.Unlock()
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err, "bob cannot know")
	synced, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Contains(t, fmt.Sprint(synced["skipped"]), "withdrawn", "bob's respond was fetched and refused")
	sessions, err := ListSessions(w.alice)
	require.NoError(t, err)
	require.Empty(t, sessions, "the author opens no session for a withdrawn intent")
}

// publish never re-sends a withdrawn card.
func TestPublishAfterWithdrawRefused(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	_, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.ErrorContains(t, err, "was withdrawn")
}

// A tombstone that reached only some relays is reported.
func TestWithdrawWarnsOnPartialTombstone(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	publishFn = func(ctx context.Context, r []string, ev nostr.Event) ([]string, error) {
		_, err := memPublish(ctx, r, ev)
		return []string{}, err
	}
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	publishFn = memPublish
	require.NoError(t, err)
	require.Contains(t, out["warning"], "reached 0 of 1")
}

// A failed tombstone publish reports card_relays_ok as an empty list.
func TestWithdrawCardErrorKeepsRelaysList(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	publishFn = func(context.Context, []string, nostr.Event) ([]string, error) { return nil, fmt.Errorf("down") }
	_, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	publishFn = memPublish
	var ee *common.ExitError
	require.ErrorAs(t, err, &ee)
	require.Equal(t, []string{}, ee.Data.(map[string]any)["card_relays_ok"])
	require.ErrorContains(t, err, "run withdraw again")
	again, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err, "a second withdraw sends the tombstone")
	require.NotEmpty(t, again["card_tombstone"])
}

// A deal both sides confirmed stands, and the card can still come down.
func TestWithdrawAfterConfirmTakesTheCardDown(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID, session := runToProposing(t, w)
	_, err := runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=420000", "--accept")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "bob")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	require.EqualValues(t, 0, out["sessions"], "the confirmed session gets no withdraw")
	require.NotEmpty(t, out["card_tombstone"])
	_, sess, err := loadSessionState(w.alice, intent2.Key{Intent: intentID, Responder: w.bobHex})
	require.NoError(t, err)
	require.Equal(t, intent2.Confirmed, sess.StateAt(nowFn()))
}

// A withdraw that runs while publish waits at its gate still wins: publish
// rechecks before it sends.
func TestPublishRechecksWithdrawAfterTheGate(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	iid, err := LookupIID(w.alice, intentID)
	require.NoError(t, err)
	sent := 0
	publishFn = func(ctx context.Context, r []string, ev nostr.Event) ([]string, error) {
		sent++
		return memPublish(ctx, r, ev)
	}
	t.Cleanup(func() { publishFn = memPublish })
	read := readGateLine
	readGateLine = func() (string, error) {
		require.NoError(t, MarkWithdrawn(w.alice, iid, nowFn()))
		return "yes\n", nil
	}
	t.Cleanup(func() { readGateLine = read })
	_, err = runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.ErrorContains(t, err, "was withdrawn")
	require.Zero(t, sent, "the old card was not re-sent")
}
