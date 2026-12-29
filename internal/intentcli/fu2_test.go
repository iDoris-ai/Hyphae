package intentcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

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
	now := time.Now().Unix()
	rec := strings.ReplaceAll(w.aliceRecord, fmt.Sprint(now+7*86400), fmt.Sprint(now+30))
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.ErrorContains(t, err, "more than 60s")
}
