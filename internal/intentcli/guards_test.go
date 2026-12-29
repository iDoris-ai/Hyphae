package intentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/storage"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// ---- wire.go ----

func TestBuildCardRejectsBadIIDAndTime(t *testing.T) {
	alice := nostr.Generate()
	body := []byte(`{"v":2,"type":"intent","category":"meal","pv":1,"summary":"hotpot","expires_at":1700003600,"via":"agent"}`)
	for _, iid := range []string{"", strings.Repeat("AB", 16), strings.Repeat("ab", 15), strings.Repeat("ab", 16) + "a", strings.Repeat("zz", 16)} {
		_, err := BuildCard(alice.Hex(), iid, body, "meal", 1_700_003_600, 1_700_000_000)
		require.ErrorContains(t, err, "iid must be 32 lowercase hex", "iid %q", iid)
	}
	for _, now := range []nostr.Timestamp{0, -1} {
		_, err := BuildCard(alice.Hex(), strings.Repeat("ab", 16), body, "meal", 1_700_003_600, now)
		require.ErrorContains(t, err, "positive time", "now %d", now)
	}
}

// ---- store.go ----

func TestStateFileShorterThanNonce(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	var loc stateLoc
	require.NoError(t, withState(alice, func(l stateLoc, _ *identityState) error { loc = l; return nil }))
	require.NoError(t, os.WriteFile(filepath.Join(loc.dir, stateFile), []byte("short"), 0600))
	_, err := ListRecords(alice)
	require.ErrorContains(t, err, "state file is truncated")
}

// Bad input is refused before the store is opened: nothing is created on disk.
func TestLoadRecordAndLookupIIDRejectBadInput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	for _, iid := range []string{"", "ab", strings.Repeat("AB", 16), strings.Repeat("ab", 16) + "00"} {
		_, err := LoadRecord(alice, iid)
		require.ErrorContains(t, err, "bad iid", "iid %q", iid)
		require.False(t, errors.Is(err, os.ErrNotExist))
	}
	for _, id := range []string{"", "xyz", strings.Repeat("AB", 32), strings.Repeat("ab", 31)} {
		_, err := LookupIID(alice, id)
		require.ErrorContains(t, err, "bad event id", "id %q", id)
		require.False(t, errors.Is(err, os.ErrNotExist))
	}
	_, err := os.Stat(filepath.Join(home, identity.KeyStoreDirName))
	require.True(t, os.IsNotExist(err), "bad input touched the store: %v", err)
}

// ParseRecord does not check the iid; SaveRecord does, before it looks at the card.
func TestSaveRecordRefusesNonHexIID(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	for _, iid := range []string{strings.Repeat("AB", 16), strings.Repeat("ab", 15), strings.Repeat("g", 32)} {
		err := SaveRecord(alice, recJSON(alice, iid, ""), []byte(`{}`))
		require.ErrorContains(t, err, "needs a hex iid", "iid %q", iid)
	}
	got, err := ListRecords(alice)
	require.NoError(t, err)
	require.Empty(t, got)
}

// ---- session_store.go ----

func TestAppendEventRejectsNonPositiveObservedAt(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	ev := mustMessage(t, bob, alice.Public(), body, now+1)
	for _, at := range []int64{0, -1} {
		require.ErrorContains(t, AppendEvent(alice, key, ev, []byte(body), at), "observed_at must be positive")
	}
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	require.Empty(t, f.Log)
}

func TestAppendEventUnknownAndMismatchedSession(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	ev := mustMessage(t, bob, alice.Public(), body, now+1)
	carol := nostr.Generate().Public().Hex()
	other := intent2.Key{Intent: card.ID.Hex(), Responder: carol}
	require.ErrorIs(t, AppendEvent(alice, other, ev, []byte(body), int64(now+1)), os.ErrNotExist)

	// A session file stored under a name that is not its own key (a damaged
	// state file) takes no events.
	require.NoError(t, update(alice, func(st *identityState) error {
		st.Sessions[sessionName(other)] = st.Sessions[sessionName(key)]
		return nil
	}))
	require.ErrorContains(t, AppendEvent(alice, other, ev, []byte(body), int64(now+1)), "session key does not match the file")
	var planted SessionFile
	require.NoError(t, view(alice, func(st *identityState) error { planted = st.Sessions[sessionName(other)]; return nil }))
	require.Empty(t, planted.Log)
}

func TestLoadSessionRejectsBadKey(t *testing.T) {
	alice, bob, card, _, _ := sessionFixture(t)
	for _, key := range []intent2.Key{
		{Intent: "xyz", Responder: bob.Public().Hex()},
		{Intent: strings.ToUpper(card.ID.Hex()), Responder: bob.Public().Hex()},
		{Intent: card.ID.Hex(), Responder: ""},
		{Intent: card.ID.Hex(), Responder: strings.ToUpper(bob.Public().Hex())},
	} {
		_, err := LoadSession(alice, key)
		require.ErrorContains(t, err, "bad session key", "%+v", key)
		require.False(t, errors.Is(err, os.ErrNotExist))
	}
}

func TestSaveConsentNeedsAStoredSession(t *testing.T) {
	alice, _, card, _, _ := sessionFixture(t)
	other := intent2.Key{Intent: card.ID.Hex(), Responder: nostr.Generate().Public().Hex()}
	require.ErrorIs(t, SaveConsent(alice, other, json.RawMessage(`{"x":1}`)), os.ErrNotExist)
	sessions, err := ListSessions(alice)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
}

// A side-1 iid is the responder's own record, not tied to the card's d tag,
// so only the stored-session comparison stops it from changing.
func TestSaveSessionSide1KeepsItsIID(t *testing.T) {
	alice, bob, card, _, now := sessionFixture(t)
	raw, _ := json.Marshal(card)
	side1 := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: strings.Repeat("ef", 16)}
	putRecord(t, bob, side1.IID)
	require.NoError(t, SaveSession(bob, side1))
	moved := side1
	moved.IID = strings.Repeat("12", 16)
	putRecord(t, bob, moved.IID)
	require.ErrorContains(t, SaveSession(bob, moved), "does not match the stored session")
	f, err := LoadSession(bob, intent2.Key{Intent: card.ID.Hex(), Responder: bob.Public().Hex()})
	require.NoError(t, err)
	require.Equal(t, side1.IID, f.IID)
}

func TestSaveSessionRejectsBadSide(t *testing.T) {
	alice, bob, card, _, now := sessionFixture(t)
	raw, _ := json.Marshal(card)
	carol, dave := nostr.Generate().Public().Hex(), nostr.Generate().Public().Hex()
	iid := strings.Repeat("ab", 16)
	base := SessionFile{Intent: raw, IntentObservedAt: int64(now), IID: iid}
	cases := map[string]struct {
		sk   nostr.SecretKey
		side int
		peer string
		resp string
	}{
		"side 2":                           {alice, 2, carol, carol},
		"side 0 peer is not the responder": {alice, 0, carol, dave},
		"side 0 non-hex peer":              {alice, 0, "zz", "zz"},
		"side 0 uppercase peer":            {alice, 0, strings.ToUpper(carol), strings.ToUpper(carol)},
		"side 1 peer is not the author":    {bob, 1, carol, bob.Public().Hex()},
	}
	for name, c := range cases {
		f := base
		f.Side, f.Peer, f.Responder = c.side, c.peer, c.resp
		require.ErrorContains(t, SaveSession(c.sk, f), "bad session side", name)
		_, err := Replay(f, int64(now))
		require.ErrorContains(t, err, "bad session side", name)
	}
	sessions, err := ListSessions(alice)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
}

func TestSaveSessionNeedsIIDAndObservedAt(t *testing.T) {
	alice, bob, card, _, now := sessionFixture(t)
	raw, _ := json.Marshal(card)
	upper := strings.Repeat("EF", 16)
	putRecord(t, bob, upper) // a record under that iid exists, so only the hex check refuses
	side1 := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: upper}
	require.ErrorContains(t, SaveSession(bob, side1), "needs an iid and intent_observed_at")
	carol := nostr.Generate().Public().Hex()
	side0 := SessionFile{Intent: raw, IntentObservedAt: 0, Side: 0, Peer: carol, Responder: carol, IID: strings.Repeat("ab", 16)}
	require.ErrorContains(t, SaveSession(alice, side0), "needs an iid and intent_observed_at")
	side0.IntentObservedAt = -1
	require.ErrorContains(t, SaveSession(alice, side0), "needs an iid and intent_observed_at")
	bad := side0
	bad.IntentObservedAt, bad.Intent = int64(now), json.RawMessage(`{"id":"x"}`)
	require.Error(t, SaveSession(alice, bad))
}

func TestReplayRejectsBrokenSessionFiles(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	f, err := LoadSession(alice, key)
	require.NoError(t, err)
	noObs := f
	noObs.IntentObservedAt = 0
	_, err = Replay(noObs, int64(now))
	require.ErrorContains(t, err, "missing intent observed_at")
	garbage := f
	garbage.Intent = json.RawMessage(`{}`)
	_, err = Replay(garbage, int64(now))
	require.Error(t, err)

	// A log entry whose event JSON has no id (or no author) is skipped.
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	ev := mustMessage(t, bob, alice.Public(), body, now+1)
	noID, noAuthor := ev, ev
	noID.ID = nostr.ID{}
	noAuthor.PubKey = nostr.PubKey{}
	for name, e := range map[string]nostr.Event{"no id": noID, "no author": noAuthor} {
		g := f
		g.Log = []LogEntry{entry(t, e, body, now+1)}
		s, err := Replay(g, int64(now+2))
		require.NoError(t, err, name)
		require.Equal(t, intent2.Open, s.State(), name)
	}
	good := f
	good.Log = []LogEntry{entry(t, ev, body, now+1)}
	s, err := Replay(good, int64(now+2))
	require.NoError(t, err)
	require.Equal(t, intent2.Responded, s.State())
}

// Racing CreateSession calls for the last peer slot: exactly one wins.
func TestCreateSessionRaceForLastSlot(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	oldNow := nowFn
	nowFn = func() int64 { return int64(now) }
	t.Cleanup(func() { nowFn = oldNow })
	const rounds, racers = 4, 8
	for r := 0; r < rounds; r++ {
		iid := strings.Repeat(string("0123456789abcdef"[r]), 32)
		raw, _ := json.Marshal(savedCard(t, alice, iid, now, int64(now)+3600))
		start := make(chan struct{})
		errs := make(chan error, racers)
		var wg sync.WaitGroup
		for i := 0; i < racers; i++ {
			peer := nostr.Generate().Public().Hex()
			f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0, Peer: peer, Responder: peer, IID: iid}
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				errs <- CreateSession(alice, f, 1)
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		won := 0
		for err := range errs {
			if err == nil {
				won++
				continue
			}
			require.ErrorIs(t, err, ErrPeerLimit)
		}
		require.Equal(t, 1, won, "round %d: winners of the last slot", r)
	}
	sessions, err := ListSessions(alice)
	require.NoError(t, err)
	require.Len(t, sessions, rounds)
}

// ---- gate.go ----

func TestHumanGateNeedsExactYesAndCodes(t *testing.T) {
	injectGate(t)
	oldOut := gateOut
	gateOut = io.Discard
	t.Cleanup(func() { gateOut = oldOut })
	show := func() {}
	for _, answer := range []string{"y", "Yes", "YES", " yes", "yes please", ""} {
		gateLines = []string{answer}
		acked, err := humanGate(show, nil)
		require.ErrorContains(t, err, "not answered with yes", "answer %q", answer)
		require.Equal(t, common.ErrCodeUser, exitCode(t, err))
		require.Nil(t, acked)
	}
	must := []string{"private_place", "prepay"}
	for _, lines := range [][]string{
		{"yes", "private_plac", "prepay"},
		{"yes", "private_place", "PREPAY"},
		{"yes", "prepay", "private_place"},
		{"yes", "yes", "yes"},
	} {
		gateLines = lines
		acked, err := humanGate(show, must)
		require.ErrorContains(t, err, "not acknowledged", "lines %q", lines)
		require.Equal(t, common.ErrCodeUser, exitCode(t, err))
		require.Nil(t, acked)
	}
	gateLines = []string{"yes\r", "private_place", "prepay\r"}
	acked, err := humanGate(show, must)
	require.NoError(t, err)
	require.Equal(t, must, acked)
}

// ---- session_cmd.go ----

func TestEventIDOf(t *testing.T) {
	alice := nostr.Generate()
	card := mustCard(t, alice, strings.Repeat("ab", 16), 1_700_000_000)
	raw, _ := json.Marshal(card)
	id, err := eventIDOf(raw)
	require.NoError(t, err)
	require.Equal(t, card.ID.Hex(), id)
	zero := *card
	zero.ID = nostr.ID{}
	rawZero, _ := json.Marshal(zero)
	for name, b := range map[string]json.RawMessage{"not json": json.RawMessage(`{`), "empty": nil, "no id": json.RawMessage(`{}`), "zero id": rawZero} {
		_, err := eventIDOf(b)
		require.ErrorContains(t, err, "has no id", name)
	}
}

// route (not only respond) refuses a respond that names my own intent and comes from me.
func TestRouteRefusesRespondToMyOwnIntent(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	card := savedCard(t, alice, strings.Repeat("ab", 16), now, int64(now)+3600)
	e := &env{meHex: alice.Public().Hex(), skHex: alice.Hex(), sk: alice}
	msg := intent2.Message{Type: "respond", Ref: card.ID.Hex(),
		Envelope: social.Envelope{ID: strings.Repeat("cd", 32), Author: e.meHex, CreatedAt: int64(now) + 1}}
	_, err := e.route(msg, e.meHex, false)
	require.ErrorContains(t, err, "cannot respond to my own intent")
	sessions, err := ListSessions(alice)
	require.NoError(t, err)
	require.Empty(t, sessions)
}

// ---- terms_cmd.go ----

func TestCheckTermsOutgoingNeedsTheRecordedValue(t *testing.T) {
	now := time.Now().Unix()
	raw := fmt.Sprintf(sellRecord, strings.Repeat("aa", 16), nostr.Generate().Public().Hex(), now-100, now-1000, now+7*86400, now+7*86400, now-1000, now+7*86400)
	rec, err := intent2.ParseRecord([]byte(raw))
	require.NoError(t, err)
	sc := scenarioOf(rec)
	require.NoError(t, checkTermsOutgoing(rec, sc, "r1", map[string]any{"method": "meet", "price": int64(420000), "venue": "x"}))
	for name, terms := range map[string]map[string]any{
		"other list item": {"method": "ship"},
		"other text":      {"spot": "人民广场"},
		"other type":      {"method": int64(1)},
	} {
		require.ErrorContains(t, checkTermsOutgoing(rec, sc, "r1", terms), "value is not the recorded value", name)
	}
}

// ---- befriend.go ----

func befriendHome(t *testing.T) (me, peer nostr.PubKey) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	ks := &types.KeyStore{Identities: map[string]*types.Identity{}, Contacts: map[string]*types.Contact{}}
	require.NoError(t, identity.SaveKeyStore(ks))
	return nostr.Generate().Public(), nostr.Generate().Public()
}

func relationState(t *testing.T, me, peer nostr.PubKey) contact.State {
	t.Helper()
	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	p, err := storage.NewRelationStore(db).Get(common.EncodeNpub(me), common.EncodeNpub(peer))
	require.NoError(t, err)
	return p.Relation.State
}

func setRelation(t *testing.T, me, peer nostr.PubKey, st contact.State) {
	t.Helper()
	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	_, err = storage.NewRelationStore(db).Update(common.EncodeNpub(me), common.EncodeNpub(peer), time.Now().Unix(),
		func(p storage.PeerRelation) (storage.PeerRelation, error) {
			p.Relation.State = st
			return p, nil
		})
	require.NoError(t, err)
}

func contactsFor(t *testing.T, peer nostr.PubKey) []string {
	t.Helper()
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	var names []string
	for name, ct := range ks.Contacts {
		if ct.Npub == common.EncodeNpub(peer) {
			names = append(names, name)
		}
	}
	return names
}

func TestBefriendMakesFriendAndContactOnce(t *testing.T) {
	me, peer := befriendHome(t)
	require.NoError(t, befriend(me.Hex(), peer.Hex()))
	require.Equal(t, contact.Friend, relationState(t, me, peer))
	body := strings.TrimPrefix(common.EncodeNpub(peer), "npub1")
	require.Equal(t, []string{"intent-" + body[:8]}, contactsFor(t, peer))
	require.NoError(t, befriend(me.Hex(), peer.Hex()))
	require.Len(t, contactsFor(t, peer), 1, "a second befriend adds no second contact")
}

func TestBefriendKeepsABlockedPeerBlocked(t *testing.T) {
	me, peer := befriendHome(t)
	setRelation(t, me, peer, contact.Blocked)
	require.NoError(t, befriend(me.Hex(), peer.Hex()))
	require.Equal(t, contact.Blocked, relationState(t, me, peer))
	require.Empty(t, contactsFor(t, peer))
}

// The nickname loop is reachable: other contacts can hold every candidate name.
func TestBefriendNoFreeNickname(t *testing.T) {
	me, peer := befriendHome(t)
	body := strings.TrimPrefix(common.EncodeNpub(peer), "npub1")
	ks, err := identity.LoadKeyStore()
	require.NoError(t, err)
	for n := 8; n <= len(body); n += 4 {
		require.NoError(t, identity.AddContact(ks, "intent-"+body[:n], common.EncodeNpub(nostr.Generate().Public())))
	}
	require.ErrorContains(t, befriend(me.Hex(), peer.Hex()), "no free contact nickname")
	require.Empty(t, contactsFor(t, peer))
}

// ---- propose.go: acceptGate ----

func TestAcceptRefusesWhenThePeerFailsMyNeed(t *testing.T) {
	w := setupWorld(t, "accept")
	rec := strings.Replace(w.aliceRecord, `"inspect":{"val": true`, `"inspect":{"val": false`, 1)
	require.NotEqual(t, w.aliceRecord, rec)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	_, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond,defects,inspect")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.ErrorContains(t, err, "the peer fails my need")
	require.Equal(t, common.ErrCodeUser, exitCode(t, err))
	require.Len(t, gateLines, 1, "refused before the human gate")
}

func TestAcceptRefusesOnABlockWarning(t *testing.T) {
	w := setupWorld(t, "accept")
	rec := strings.Replace(w.aliceRecord, `"friends_only": false`, `"friends_only": true`, 1)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	alicePK, bobPK := w.alice.Public(), w.bob.Public()
	setRelation(t, alicePK, bobPK, contact.Friend) // friends_only lets bob's respond in
	_, session := runToProposing(t, w)
	setRelation(t, alicePK, bobPK, contact.Stranger) // then the friendship ends
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("accept", session, "--as", "alice")...)
	require.ErrorContains(t, err, "block warning friends_only")
	require.Equal(t, common.ErrCodeUser, exitCode(t, err))
	require.Len(t, gateLines, 1, "refused before the human gate")
}

// date's must-disclose list is symmetric: the responder's own age_band is missing.
func TestDateAcceptNeedsBothSidesMustDisclose(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	dir := t.TempDir()
	af, bf := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	require.NoError(t, os.WriteFile(af, []byte(fmt.Sprintf(dateRecord, strings.Repeat("a1", 16), w.aliceHex, now-100, now+86400, "m")), 0600))
	require.NoError(t, os.WriteFile(bf, []byte(fmt.Sprintf(dateRecord, strings.Repeat("b1", 16), w.bobHex, now-100, now+86400, "f")), 0600))
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", af)...)
	require.NoError(t, err)
	resp, err := runIntent(t, addRelay("respond", pub["intent"].(string), "--as", "bob", "--file", bf, "--fields", "gender")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "gender,age_band")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.ErrorContains(t, err, "must be disclosed before any accept: [side 1 age_band]")
	require.Len(t, gateLines, 1, "refused before the human gate")
}

// ---- actions.go: withdraw; confirm.go ----

func runToMatched(t *testing.T, w *world) (string, string) {
	t.Helper()
	intentID, session := runToProposing(t, w)
	_, err := runIntent(t, addRelay("propose", session, "--as", "alice",
		"--set", "price=420000", "--set", "spot=徐家汇地铁站 9 号口", "--accept")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "matched", out["sessions"].([]any)[0].(map[string]any)["state"])
	return intentID, session
}

func TestConfirmedSessionsRefuseWithdrawAndASecondConfirm(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID, session := runToMatched(t, w)
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.NoError(t, err)

	// Still Matched (bob has not confirmed), but alice has nothing left to confirm.
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.ErrorContains(t, err, "nothing to confirm")
	require.Len(t, gateLines, 1, "refused before the human gate")

	memMu.Lock()
	before := len(memEvents)
	memMu.Unlock()
	_, err = runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.ErrorContains(t, err, "I confirmed: withdraw is no longer allowed")
	require.Equal(t, common.ErrCodeUser, exitCode(t, err))

	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "bob")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, "confirmed", out["sessions"].([]any)[0].(map[string]any)["state"])
	// Confirmed by both sides: the session is over, withdraw sends it nothing,
	// and it no longer keeps the card up (the tombstone goes out).
	out, err = runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	require.EqualValues(t, 0, out["sessions"])
	require.NotEmpty(t, out["card_tombstone"])

	// No withdraw message went out: only bob's confirm, alice's reveal and,
	// last, the card tombstone were published in between.
	memMu.Lock()
	defer memMu.Unlock()
	cards := 0
	for _, ev := range memEvents[before:] {
		if ev.PubKey == w.alice.Public() && ev.Tags.Find("p") == nil {
			cards++
			require.Equal(t, out["card_tombstone"], ev.ID.Hex())
		}
	}
	require.Equal(t, 1, cards)
	require.Equal(t, 3, len(memEvents)-before)
}

// A Confirmed session whose confirm of mine is logged but on no relay yet is
// not over for the peer: withdraw reports it and keeps the card up.
func TestWithdrawKeepsTheCardWhileMyConfirmIsPending(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID, session := runToMatched(t, w)
	alicePub := w.alice.Public()
	publishFn = func(ctx context.Context, relays []string, ev nostr.Event) ([]string, error) {
		if ev.PubKey == alicePub && ev.Tags.Find("p") != nil {
			return nil, errors.New("relay down")
		}
		return memPublish(ctx, relays, ev)
	}
	gateLines = []string{"yes"}
	_, err := runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.Error(t, err, "logged, not published")
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("confirm", session, "--as", "bob")...)
	require.NoError(t, err)
	_, _ = runIntent(t, addRelay("sync", "--as", "alice")...) // brings bob's confirm in; my resend fails
	f, sess, err := loadSessionState(w.alice, intent2.Key{Intent: session[:64], Responder: w.bobHex})
	require.NoError(t, err)
	require.Equal(t, intent2.Confirmed, sess.State())
	require.True(t, hasPending(f, sess.AppliedIDs()))
	wd, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.ErrorContains(t, err, "my closing message is logged but on no relay yet")
	require.Empty(t, wd["card_tombstone"])
}

// via (01 §3.2): a published card passed the human gate, so it says human; a
// respond says human only when a person runs it at an interactive terminal.
func TestViaFollowsHowTheCommandRan(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	memMu.Lock()
	var card map[string]any
	require.NoError(t, json.Unmarshal([]byte(memEvents[0].Content), &card))
	memMu.Unlock()
	require.Equal(t, "human", card["via"])

	viaOf := func(session string) any {
		f, err := LoadSession(w.bob, intent2.Key{Intent: session[:64], Responder: w.bobHex})
		require.NoError(t, err)
		var body map[string]any
		require.NoError(t, json.Unmarshal(f.Log[0].Plain, &body))
		return body["via"]
	}
	gateTTY = false // e.g. an agent running the command
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err)
	require.Equal(t, "agent", viaOf(resp["session"].(string)))

	w2 := setupWorld(t, "accept")
	intentID = publishAlice(t, w2) // gateTTY is true again: a person at the terminal
	resp, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w2.bobFile, "--fields", "method")...)
	require.NoError(t, err)
	w.bob, w.bobHex = w2.bob, w2.bobHex
	require.Equal(t, "human", viaOf(resp["session"].(string)))
}

// peerInfo takes first-seen from the relation store, not from the session, and
// leaves the invite chain unknown.
func TestPeerInfoFirstSeenFromRelations(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	me, peer := nostr.Generate().Public(), nostr.Generate().Public()
	f := SessionFile{Peer: peer.Hex(), IntentObservedAt: time.Now().Unix()}
	pi := peerInfo(me.Hex(), f)
	require.Equal(t, int64(0), pi.FirstSeenAt, "no stored contact: not the session's creation")
	require.Nil(t, pi.Chain)
	require.Equal(t, "stranger", pi.Relation)

	db, err := storage.OpenDB()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	first := time.Now().Unix() - 30*86400
	_, err = storage.NewRelationStore(db).Update(common.EncodeNpub(me), common.EncodeNpub(peer), first,
		func(p storage.PeerRelation) (storage.PeerRelation, error) {
			p.Relation.State = contact.Friend
			return p, nil
		})
	require.NoError(t, err)
	pi = peerInfo(me.Hex(), f)
	require.Equal(t, first, pi.FirstSeenAt)
	require.Equal(t, "friend", pi.Relation)
}

// openAny reads the p tag of my own message without a nil check: signedIntent
// only lets an intent message through with exactly one well-formed p tag.
func TestOpenAnyOwnMessageNeedsOneP(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	e := &env{meHex: alice.Public().Hex(), skHex: alice.Hex(), sk: alice}
	body := `{"v":2,"type":"withdraw","intent":"` + strings.Repeat("ab", 32) + `"}`
	ev := mustMessage(t, alice, bob.Public(), body, 1_700_000_000)
	opened, other, err := e.openAny(&ev)
	require.NoError(t, err)
	require.Equal(t, bob.Public().Hex(), other)
	require.Equal(t, body, string(opened.Content))
	resign := func(tags nostr.Tags) *nostr.Event {
		cp := ev
		cp.Tags = tags
		require.NoError(t, cp.Sign(alice))
		return &cp
	}
	var noP, twoP, shortP nostr.Tags
	for _, tag := range ev.Tags {
		if tag[0] != "p" {
			noP = append(noP, tag)
		}
	}
	twoP = append(append(nostr.Tags{}, ev.Tags...), nostr.Tag{"p", bob.Public().Hex()})
	shortP = append(append(nostr.Tags{}, noP...), nostr.Tag{"p"})
	for name, tags := range map[string]nostr.Tags{"no p": noP, "two p": twoP, "p without value": shortP} {
		_, _, err := e.openAny(resign(tags))
		require.Error(t, err, name)
	}
}
