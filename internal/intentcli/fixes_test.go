package intentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

func publishAlice(t *testing.T, w *world) string {
	t.Helper()
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.NoError(t, err)
	return pub["intent"].(string)
}

func respondBob(t *testing.T, w *world, intentID string) string {
	t.Helper()
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method,pay_when")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	return resp["session"].(string)
}

func exitCode(t *testing.T, err error) string {
	t.Helper()
	var ee *common.ExitError
	require.ErrorAs(t, err, &ee)
	return ee.Code
}

func TestFindDropsReplacedVersionsAndFailsWhenAllRelaysFail(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	body := fmt.Sprintf(`{"v":2,"type":"intent","category":"trade","pv":1,"role":"sell","summary":"v%%d","expires_at":%d,"via":"agent"}`, now+3600)
	for i, at := range []int64{now - 20, now - 10} {
		ev, err := BuildCard(w.alice.Hex(), strings.Repeat("cd", 16), []byte(fmt.Sprintf(body, i)), "trade", now+3600, nostr.Timestamp(at))
		require.NoError(t, err)
		memEvents = append(memEvents, *ev)
	}
	find, err := runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	cards := find["cards"].([]any)
	require.Len(t, cards, 1, "NIP-33: only the newest version of one card")
	require.Equal(t, "v1", cards[0].(map[string]any)["summary"])
	// A newer version that already expired takes the card down: the old one is not shown.
	gone := fmt.Sprintf(`{"v":2,"type":"intent","category":"trade","pv":1,"role":"sell","summary":"v2","expires_at":%d,"via":"agent"}`, now-1)
	ev, err := BuildCard(w.alice.Hex(), strings.Repeat("cd", 16), []byte(gone), "trade", now-1, nostr.Timestamp(now-5))
	require.NoError(t, err)
	memEvents = append(memEvents, *ev)
	find, err = runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.NoError(t, err)
	require.Empty(t, find["cards"])

	fetchFn = func(context.Context, []string, nostr.Filter, time.Duration) ([]nostr.Event, []string) {
		return nil, []string{relayArg}
	}
	_, err = runIntent(t, addRelay("find", "--as", "bob", "--category", "trade")...)
	require.Error(t, err)
	require.Equal(t, common.ErrCodeNetwork, exitCode(t, err))
}

func TestRepublishSameIIDResendsTheSameCard(t *testing.T) {
	w := setupWorld(t, "accept")
	first := publishAlice(t, w)
	second := publishAlice(t, w)
	require.Equal(t, first, second, "a retry resends the stored signed card")
	iid, err := LookupIID(w.alice, first)
	require.NoError(t, err)
	require.Equal(t, strings.Repeat("aa", 16), iid)

	changed := strings.Replace(w.aliceRecord, "徐汇面交", "静安面交", 1)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(changed), 0600))
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("publish", "--as", "alice", "--file", w.aliceFile)...)
	require.ErrorContains(t, err, "already published")
}

func TestRespondRefusesSecondRespondAndOwnCard(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	_, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond,defects,inspect")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	before := logLen(w.bob, key)
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.ErrorContains(t, err, "already responded")
	require.Equal(t, before, logLen(w.bob, key), "the log survives a second respond")

	_, err = runIntent(t, addRelay("respond", intentID, "--as", "alice", "--file", w.aliceFile, "--fields", "item")...)
	require.ErrorContains(t, err, "my own intent")
	sessions, err := ListSessions(w.alice)
	require.NoError(t, err)
	require.Len(t, sessions, 1, "no poisoned self-session is stored")
}

func TestWithdrawTakesAsAndSkipsFinishedSessions(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	out, err := runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err)
	require.EqualValues(t, 1, out["sessions"])
	out, err = runIntent(t, addRelay("withdraw", intentID, "--as", "alice")...)
	require.NoError(t, err, "a rerun skips the withdrawn session")
	require.EqualValues(t, 0, out["sessions"])
	_, err = runIntent(t, addRelay("decline", session, "--as", "bob", "--code", "no_fit", "--reason", "religion")...)
	require.ErrorContains(t, err, "no_fit")
	_, err = runIntent(t, addRelay("decline", "", "--as", "bob", "--code", "human")...)
	require.ErrorContains(t, err, "want a session id")
}

func TestRevealStaysInTheLogAndIsSentOnce(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToProposing(t, w)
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
	conf, err := runIntent(t, addRelay("confirm", session, "--as", "alice")...)
	require.NoError(t, err)
	require.NotNil(t, conf["reveal"], "bob confirmed first: alice reveals at once")

	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	f, err := LoadSession(w.alice, key)
	require.NoError(t, err)
	types := []string{}
	for _, ent := range f.Log {
		var h struct{ Type string }
		require.NoError(t, json.Unmarshal(ent.Plain, &h))
		types = append(types, h.Type)
	}
	require.Contains(t, types, "reveal", "the reveal is not lost from the log")
	again, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, again["revealed"], "no second reveal")
}

func TestSyncRecoversAMessageSentButNotLogged(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	n := logLen(w.alice, key)
	// Alice's disclose reached the relay, then the process died before logging it.
	body := fmt.Sprintf(`{"v":2,"type":"disclose","intent":%q,"round":1,"fields":{"cond":"good"}}`, intentID)
	ev, err := BuildMessage(w.alice.Hex(), w.bob.Public(), []byte(body), nostr.Now())
	require.NoError(t, err)
	_, err = memPublish(context.Background(), []string{relayArg}, *ev)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, n+1, logLen(w.alice, key))
	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	require.Equal(t, "good", s.View(0)["cond"])
}

func TestAcceptChecks(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	// The seller has not disclosed cond/defects yet: no accept from either side.
	_, err := runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=450000,cur=cny", "--accept")...)
	require.ErrorContains(t, err, "must be disclosed")
	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond,defects,inspect")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	// Accepting the card itself (4500) is over bob's 4300 limit: human gate.
	gateTTY = false
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.ErrorContains(t, err, "interactive terminal")
	gateTTY = true
	// Bob's first proposal carries a spot alice's record does not have;
	// alice may still counter only the price (inherited terms are bob's).
	_, err = runIntent(t, addRelay("propose", session, "--as", "bob", "--set", fmt.Sprintf("price=400000,cur=cny,time=%d", time.Now().Unix()+3600), "--set", "spot=人民广场, 1 号口")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=420000")...)
	require.NoError(t, err)
	require.Equal(t, "人民广场, 1 号口", out["terms"].(map[string]any)["spot"])
}

const dateRecord = `{"v":1,"iid":"%s","category":"date","pv":1,
 "principal":{"key":"%s","adult":true},"agent":{"name":"agent24","ver":"0.9.2"},
 "summary":"在上海，喜欢徒步和看展，认真找对象","approved_at":%d,
 "area":"上海","geo":"wtw3","expires_at":%d,"prov":{"area":"said"},
 "offer":{"seek":{"val":"partner","tier":"public","src":"said"},
   "gender":{"val":"%s","tier":"match_only","reveal":"r0","src":"said"},
   "age_band":{"val":"30_34","tier":"match_only","reveal":"r0","src":"said"}},
 "need":[],"pref":[],
 "mandate":{"auto":"disclose","limits":{},"gate":{"chain":true,"min_score":0,"friends_only":false},"peers":3,"proposals":0}}`

func TestDatePreApprovedConfirmWithoutProposal(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	dir := t.TempDir()
	af, bf := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	require.NoError(t, os.WriteFile(af, []byte(fmt.Sprintf(dateRecord, strings.Repeat("a1", 16), w.aliceHex, now-100, now+86400, "m")), 0600))
	require.NoError(t, os.WriteFile(bf, []byte(fmt.Sprintf(dateRecord, strings.Repeat("b1", 16), w.bobHex, now-100, now+86400, "f")), 0600))
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", af)...)
	require.NoError(t, err)
	intentID := pub["intent"].(string)
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", bf, "--fields", "gender,age_band", "--ask", "gender,age_band")...)
	require.NoError(t, err)
	session := resp["session"].(string)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "time=1797055200")...)
	require.ErrorContains(t, err, "mandate.proposals")
	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "gender,age_band")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	gateLines = []string{"yes"} // accept is human-only in date; the final confirmation is shown
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("accept", session, "--as", "alice")...)
	require.NoError(t, err)
	// One relay did not answer: a decline could be there, so no automatic confirm.
	fetchFn = func(ctx context.Context, r []string, f nostr.Filter, d time.Duration) ([]nostr.Event, []string) {
		evs, _ := memFetch(ctx, r, f, d)
		return evs, []string{"ws://down.local"}
	}
	partial, err := runIntent(t, addRelay("sync", "--as", "alice", "--relay", "ws://down.local")...)
	require.NoError(t, err)
	require.Empty(t, partial["confirmed"])
	fetchFn = memFetch
	syncA, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Len(t, syncA["confirmed"].([]any), 1, "alice's accept pre-approved her confirm")
	syncB, err := runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	require.Len(t, syncB["confirmed"].([]any), 1)
	show, err := runIntent(t, addRelay("show", session, "--as", "bob")...)
	require.NoError(t, err)
	require.Equal(t, "confirmed", show["state"])
}

func TestPeersCapAndBlockedPeer(t *testing.T) {
	w := setupWorld(t, "accept")
	rec := strings.Replace(w.aliceRecord, `"peers": 5`, `"peers": 1`, 1)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)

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
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "carol", "--file", cf, "--fields", "method")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Len(t, out["skipped"].([]any), 1, "peers=1: carol's respond is dropped")
	sessions, err := ListSessions(w.alice)
	require.NoError(t, err)
	require.Len(t, sessions, 1)

	db, err := storage.OpenDB()
	require.NoError(t, err)
	me, _ := common.ParsePublicKey(w.aliceHex)
	peer, _ := common.ParsePublicKey(w.bobHex)
	_, err = storage.NewRelationStore(db).Update(common.EncodeNpub(me), common.EncodeNpub(peer), time.Now().Unix(),
		func(p storage.PeerRelation) (storage.PeerRelation, error) {
			p.Relation = contact.Relation{State: contact.Blocked}
			return p, nil
		})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	_, err = runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond")...)
	require.Error(t, err)
	require.Equal(t, common.ErrCodePeerBlocked, exitCode(t, err))
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	before := logLen(w.alice, key)
	_, err = runIntent(t, addRelay("decline", session, "--as", "bob", "--code", "human")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Equal(t, before, logLen(w.alice, key), "a blocked peer's messages are not applied")
}

func TestMyRoundIgnoresAPendingDisclose(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	session := respondBob(t, w, intentID)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	_, err := runIntent(t, addRelay("disclose", session, "--as", "alice", "--fields", "cond")...)
	require.NoError(t, err)
	// A round-3 disclose of alice's in the log that cannot apply (pending).
	body := fmt.Sprintf(`{"v":2,"type":"disclose","intent":%q,"round":3,"fields":{"spot":"徐家汇地铁站 9 号口"}}`, intentID)
	ev, err := BuildMessage(w.alice.Hex(), w.bob.Public(), []byte(body), nostr.Now()+1)
	require.NoError(t, err)
	require.NoError(t, AppendEvent(w.alice, key, *ev, []byte(body), time.Now().Unix()))
	f, err := LoadSession(w.alice, key)
	require.NoError(t, err)
	require.Equal(t, 1, myRound(f, w.aliceHex), "the applied round 1 counts, the pending round 3 does not")
	require.Equal(t, "r1", stageOf(f, w.aliceHex))
}

func TestRespondRetryRecoversAPublishedRespond(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	memMu.Lock()
	card := memEvents[0]
	memMu.Unlock()
	rawCard, err := json.Marshal(card)
	require.NoError(t, err)
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	// A first respond was saved as an empty session, reached the relay, and
	// the process died before logging it.
	require.NoError(t, SaveRecordOnly(w.bob, []byte(w.bobRecord), time.Now().Unix()))
	require.NoError(t, SaveSession(w.bob, SessionFile{Intent: rawCard, IntentObservedAt: time.Now().Unix(), Side: 1,
		Peer: w.aliceHex, Responder: w.bobHex, IID: strings.Repeat("bb", 16)}))
	body := fmt.Sprintf(`{"v":2,"type":"respond","intent":%q,"fields":{"method":["meet"]},"via":"agent"}`, intentID)
	ev, err := BuildMessage(w.bob.Hex(), w.alice.Public(), []byte(body), nostr.Now())
	require.NoError(t, err)
	_, err = memPublish(context.Background(), []string{relayArg}, *ev)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method,pay_when")...)
	require.ErrorContains(t, err, "already responded")
	f, err := LoadSession(w.bob, key)
	require.NoError(t, err)
	require.Len(t, f.Log, 1)
	id, err := rawEventID(f.Log[0].Event)
	require.NoError(t, err)
	require.Equal(t, ev.ID.Hex(), id, "the original respond is recovered, no second one is signed")
}

func TestGateRefusesWhenTheSessionMovedMeanwhile(t *testing.T) {
	w := setupWorld(t, "disclose") // bob's accept is human-gated
	_, session := runToProposing(t, w)
	_, err := runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=420000", "--accept")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "bob")...)
	require.NoError(t, err)
	key := intent2.Key{Intent: session[:64], Responder: w.bobHex}
	before := logLen(w.bob, key)
	// While the person reads the final confirmation, a sync applies a new
	// disclose (here: bob's own round 1, from another device).
	readGateLine = func() (string, error) {
		body := fmt.Sprintf(`{"v":2,"type":"disclose","intent":%q,"round":1,"fields":{"inspect":true}}`, key.Intent)
		ev, err := BuildMessage(w.bob.Hex(), w.alice.Public(), []byte(body), nostr.Now())
		require.NoError(t, err)
		require.NoError(t, AppendEvent(w.bob, key, *ev, []byte(body), time.Now().Unix()))
		return "yes\n", nil
	}
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.ErrorContains(t, err, "changed while waiting")
	require.Equal(t, before+1, logLen(w.bob, key), "no accept was sent")

	// A message that does not apply (pending) still stops the send: its text
	// could raise a warning the person never saw.
	readGateLine = func() (string, error) {
		body := fmt.Sprintf(`{"v":2,"type":"disclose","intent":%q,"round":4,"fields":{"spot":"https://pay.example"}}`, key.Intent)
		ev, err := BuildMessage(w.alice.Hex(), w.bob.Public(), []byte(body), nostr.Now())
		require.NoError(t, err)
		require.NoError(t, AppendEvent(w.bob, key, *ev, []byte(body), time.Now().Unix()))
		return "yes\n", nil
	}
	_, err = runIntent(t, addRelay("accept", session, "--as", "bob")...)
	require.ErrorContains(t, err, "changed while waiting")
}

func TestFriendsOnlyGateDropsStrangers(t *testing.T) {
	w := setupWorld(t, "accept")
	rec := strings.Replace(w.aliceRecord, `"friends_only": false`, `"friends_only": true`, 1)
	require.NoError(t, os.WriteFile(w.aliceFile, []byte(rec), 0600))
	intentID := publishAlice(t, w)
	_, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.NoError(t, err)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Len(t, out["skipped"].([]any), 1)
	sessions, err := ListSessions(w.alice)
	require.NoError(t, err)
	require.Empty(t, sessions)
}

func TestProposeAcceptAcksTheNewTermsDangers(t *testing.T) {
	w := setupWorld(t, "accept")
	_, session := runToProposing(t, w)
	_, err := runIntent(t, addRelay("disclose", session, "--as", "bob", "--fields", "inspect")...)
	require.NoError(t, err)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"} // the danger code of the NEW terms is not typed
	_, err = runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=420000", "--set", "spot_kind=home", "--accept")...)
	require.ErrorContains(t, err, "no scripted gate line")
	gateLines = []string{"yes", "private_place"}
	out, err := runIntent(t, addRelay("propose", session, "--as", "alice", "--set", "price=420000", "--set", "spot_kind=home", "--accept")...)
	require.NoError(t, err)
	require.NotNil(t, out["accept"])
}

// #444 review: my own friends_only gate holds on respond, before any session
// exists or anything is published.
func TestRespondHonoursMyFriendsOnlyGate(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	rec := strings.Replace(w.bobRecord, `"friends_only": false`, `"friends_only": true`, 1)
	require.NotEqual(t, w.bobRecord, rec)
	require.NoError(t, os.WriteFile(w.bobFile, []byte(rec), 0600))
	_, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.ErrorContains(t, err, "gate.friends_only")
	sessions, err := ListSessions(w.bob)
	require.NoError(t, err)
	require.Empty(t, sessions)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, out["skipped"])
	sessions, err = ListSessions(w.alice)
	require.NoError(t, err)
	require.Empty(t, sessions)
}

// #444 review: an unsent session opened with another record is not reused,
// and --timeout / --file are bounded.
func TestRespondRefusesAnotherRecordsSessionAndBadInputs(t *testing.T) {
	w := setupWorld(t, "accept")
	intentID := publishAlice(t, w)
	_, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method", "--timeout", "9223372037")...)
	require.ErrorContains(t, err, "--timeout 1..120")
	big := filepath.Join(t.TempDir(), "big.json")
	require.NoError(t, os.WriteFile(big, []byte(strings.Repeat(" ", maxRecordFile+1)), 0600))
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", big, "--fields", "method")...)
	require.ErrorContains(t, err, "larger than")

	rf, err := LoadRecord(w.alice, strings.Repeat("aa", 16))
	require.NoError(t, err)
	f := SessionFile{Intent: rf.Event, IntentObservedAt: time.Now().Unix(), Side: 1,
		Peer: w.aliceHex, Responder: w.bobHex, IID: strings.Repeat("cc", 16)}
	other := strings.Replace(w.bobRecord, strings.Repeat("bb", 16), strings.Repeat("cc", 16), 1)
	require.NoError(t, SaveRecordOnly(w.bob, []byte(other), time.Now().Unix()))
	require.NoError(t, CreateSession(w.bob, f, 10))
	_, err = runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", w.bobFile, "--fields", "method")...)
	require.ErrorContains(t, err, "was opened with record "+strings.Repeat("cc", 16))
}

// TestSyncEvictionBlocksPreApprovedConfirm: a full log that drops a message
// seen in this sync leaves the sync incomplete, so no pre-approved confirm
// goes out, and the new message is still reported (#455 N1, N2).
func TestSyncEvictionBlocksPreApprovedConfirm(t *testing.T) {
	w := setupWorld(t, "accept")
	now := time.Now().Unix()
	dir := t.TempDir()
	af, bf := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	require.NoError(t, os.WriteFile(af, []byte(fmt.Sprintf(dateRecord, strings.Repeat("a1", 16), w.aliceHex, now-100, now+86400, "m")), 0600))
	require.NoError(t, os.WriteFile(bf, []byte(fmt.Sprintf(dateRecord, strings.Repeat("b1", 16), w.bobHex, now-100, now+86400, "f")), 0600))
	gateLines = []string{"yes"}
	pub, err := runIntent(t, addRelay("publish", "--as", "alice", "--file", af)...)
	require.NoError(t, err)
	intentID := pub["intent"].(string)
	resp, err := runIntent(t, addRelay("respond", intentID, "--as", "bob", "--file", bf, "--fields", "gender,age_band", "--ask", "gender,age_band")...)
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
	require.NoError(t, err)
	// Bob repeats his accept twice later; a repeat changes nothing in the fold.
	key := intent2.Key{Intent: intentID, Responder: w.bobHex}
	accept := fmt.Sprintf(`{"v":2,"type":"accept","intent":%q}`, intentID)
	repeat := func(at int64) {
		ev, err := BuildMessage(w.bob.Hex(), w.alice.Public(), []byte(accept), nostr.Timestamp(at))
		require.NoError(t, err)
		_, err = memPublish(context.Background(), []string{relayArg}, *ev)
		require.NoError(t, err)
	}
	repeat(now + 20)
	_, err = runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	gateLines = []string{"yes"}
	_, err = runIntent(t, addRelay("accept", session, "--as", "alice")...)
	require.NoError(t, err)
	f, err := LoadSession(w.alice, key)
	require.NoError(t, err)
	n := 0
	for _, ent := range f.Log {
		if canon(ent).Author == w.bobHex {
			n++
		}
	}
	defer func(m int) { maxLog = m }(maxLog)
	maxLog = n // bob is at the cap: an earlier repeat evicts the later one
	repeat(now + 10)
	out, err := runIntent(t, addRelay("sync", "--as", "alice")...)
	require.NoError(t, err)
	require.Empty(t, out["confirmed"], "a dropped message may be a decline: no automatic confirm")
	require.Contains(t, fmt.Sprint(out["sessions"]), "accept", "the swapped-in message is reported")
	_, s, err := loadSessionState(w.alice, key)
	require.NoError(t, err)
	require.Equal(t, intent2.Matched, s.State(), "the fold itself did not change")
}
