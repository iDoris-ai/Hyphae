package intentcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func TestSessionAppendAndReplay(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice, bob := nostr.Generate(), nostr.Generate()
	me := alice
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := savedCard(t, alice, iid, now, int64(now)+3600)
	rawAgain, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	f := SessionFile{
		Intent: rawAgain, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
	}
	if err := SaveSession(me, f); err != nil {
		t.Fatal(err)
	}
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	msg := mustMessage(t, bob, alice.Public(), body, now+2)
	key := intent2.Key{Intent: card.ID.Hex(), Responder: bob.Public().Hex()}
	if err := AppendEvent(me, key, msg, nil, int64(now+2)); err == nil {
		t.Fatal("empty plain accepted")
	}
	if err := AppendEvent(me, key, msg, bytes.Repeat([]byte("a"), social.MaxContentBytes+1), int64(now+2)); err == nil {
		t.Fatal("oversize plain accepted")
	}
	if err := AppendEvent(me, key, msg, []byte(body), int64(now+2)); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(me, key, msg, []byte(body), int64(now+3)); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSession(me, key)
	if err != nil || len(loaded.Log) != 1 || loaded.RevealedSent || loaded.Side != 0 {
		t.Fatalf("session %+v %v", loaded, err)
	}
	if loaded.Log[0].ObservedAt != int64(now+2) {
		t.Fatalf("redelivery of an applied event moved its observed_at to %d", loaded.Log[0].ObservedAt)
	}
	if string(loaded.Log[0].Plain) != body || loaded.Log[0].Event == nil {
		t.Fatalf("stored plain %+v", loaded.Log[0])
	}
	sessions, err := ListSessions(me)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %d %v", len(sessions), err)
	}
	s, pending, err := Replay(loaded, 1_800_000_000)
	if err != nil || len(pending) != 0 || s.State() != intent2.Responded {
		t.Fatalf("replay: state %v pending %d err %v", s.State(), len(pending), err)
	}
}

func TestReplayOutOfOrderAndVoid(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("cd", 16)
	card := mustCard(t, alice, iid, now)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	base := SessionFile{
		Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
	}
	acceptABody := `{"v":2,"type":"accept","intent":"` + id + `"}`
	acceptBBody := `{"v":2,"type":"accept","intent":"` + id + `"}`
	respondBody := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	acceptA := mustMessage(t, alice, bob.Public(), acceptABody, now+3)
	acceptB := mustMessage(t, bob, alice.Public(), acceptBBody, now+4)
	respond := mustMessage(t, bob, alice.Public(), respondBody, now+2)
	f := base
	f.Log = []LogEntry{
		entry(t, acceptA, acceptABody, now+3),
		entry(t, acceptB, acceptBBody, now+4),
		entry(t, respond, respondBody, now+2),
	}
	s, pending, err := Replay(f, 1_800_000_000)
	if err != nil || len(pending) != 0 || s.State() != intent2.Matched {
		t.Fatalf("out of order: state %v pending %d err %v", s.State(), len(pending), err)
	}

	propABody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"budget":1}}`
	propBBody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"budget":2}}`
	propA := mustMessage(t, alice, bob.Public(), propABody, now+5)
	propB := mustMessage(t, bob, alice.Public(), propBBody, now+6)
	f.Log = []LogEntry{
		{Event: json.RawMessage(`{"not":"an event"}`), ObservedAt: int64(now + 1)},
		entry(t, respond, respondBody, now+2),
		entry(t, propA, propABody, now+5),
		entry(t, propB, propBBody, now+6),
	}
	s, pending, err = Replay(f, 1_800_000_000)
	if err != nil || len(pending) != 0 || s.State() != intent2.Proposing {
		t.Fatalf("void replay: state %v pending %d err %v", s.State(), len(pending), err)
	}
	got, _, _, ok := s.CurrentProposal()
	if !ok || got != propA.ID.Hex() {
		t.Fatalf("current proposal %s ok %v, want %s", got, ok, propA.ID.Hex())
	}
}

// #453 question: B's accept of its own opening propB arrives before propB,
// which then loses the crossing with A's propA. The accept is void too and
// must not stay pending.
func TestAcceptOfLaterVoidProposalNotPending(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("cd", 16)
	card := mustCard(t, alice, iid, now)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	respondBody := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	propABody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"budget":1}}`
	propBBody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"budget":2}}`
	respond := mustMessage(t, bob, alice.Public(), respondBody, now+2)
	propA := mustMessage(t, alice, bob.Public(), propABody, now+3)
	propB := mustMessage(t, bob, alice.Public(), propBBody, now+3)
	acceptBBody := `{"v":2,"type":"accept","intent":"` + id + `","proposal":"` + propB.ID.Hex() + `"}`
	acceptB := mustMessage(t, bob, alice.Public(), acceptBBody, now+4)
	f := SessionFile{
		Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
		Log: []LogEntry{
			entry(t, respond, respondBody, now+2),
			entry(t, propA, propABody, now+3),
			entry(t, acceptB, acceptBBody, now+5),
			entry(t, propB, propBBody, now+6),
		},
	}
	r, err := replay(f, 1_800_000_000)
	if err != nil || len(r.pending) != 0 || r.s.State() != intent2.Proposing {
		t.Fatalf("state %v pending %d err %v", r.s.State(), len(r.pending), err)
	}
	if !errors.Is(r.fates[acceptB.ID.Hex()], intent2.ErrVoid) {
		t.Fatalf("accept fate %v, want ErrVoid", r.fates[acceptB.ID.Hex()])
	}
	// Same when propB first waits as too early and turns void while retried.
	late := now + social.MaxClockSkew + 100
	propB = mustMessage(t, bob, alice.Public(), propBBody, late)
	acceptBBody = `{"v":2,"type":"accept","intent":"` + id + `","proposal":"` + propB.ID.Hex() + `"}`
	acceptB = mustMessage(t, bob, alice.Public(), acceptBBody, now+4)
	f.Log[2], f.Log[3] = entry(t, acceptB, acceptBBody, now+5), entry(t, propB, propBBody, now+6)
	r, err = replay(f, 1_800_000_000)
	if err != nil || len(r.pending) != 0 || !errors.Is(r.fates[acceptB.ID.Hex()], intent2.ErrVoid) {
		t.Fatalf("too early: pending %d accept fate %v err %v", len(r.pending), r.fates[acceptB.ID.Hex()], err)
	}
}

func TestPendingCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ef", 16)
	card := savedCard(t, alice, iid, now, int64(now)+3600)
	raw, _ := json.Marshal(card)
	me := alice
	f := SessionFile{
		Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
	}
	if err := SaveSession(me, f); err != nil {
		t.Fatal(err)
	}
	key := intent2.Key{Intent: card.ID.Hex(), Responder: bob.Public().Hex()}
	body := `{"v":2,"type":"disclose","intent":"` + card.ID.Hex() + `","round":1,"fields":{"split":"aa"}}`
	var first nostr.Event
	for i := 0; i < maxPending; i++ {
		ev := mustMessage(t, bob, alice.Public(), body, now+nostr.Timestamp(i+1))
		if i == 0 {
			first = ev
		}
		if err := AppendEvent(me, key, ev, []byte(body), int64(now)+int64(i)+1); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}
	extra := mustMessage(t, bob, alice.Public(), body, now+maxPending+1)
	if err := AppendEvent(me, key, extra, []byte(body), int64(now)+maxPending+1); err == nil {
		t.Fatal("pending cap accepted another event")
	}
	if err := AppendEvent(me, key, first, []byte(body), int64(now)+1); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSession(me, key)
	if err != nil || len(loaded.Log) != maxPending {
		t.Fatalf("log len %d %v", len(loaded.Log), err)
	}
	if string(loaded.Log[0].Plain) != body {
		t.Fatal("pending entry lost its plain body")
	}
}

func mustMessage(t *testing.T, sk nostr.SecretKey, peer nostr.PubKey, body string, now nostr.Timestamp) nostr.Event {
	t.Helper()
	ev, err := BuildMessage(sk.Hex(), peer, []byte(body), now)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Content == body || bytes.Contains([]byte(ev.Content), []byte(`"type"`)) {
		t.Fatal("BuildMessage left protocol plaintext in the event content")
	}
	return *ev
}

func entry(t *testing.T, ev nostr.Event, plain string, at nostr.Timestamp) LogEntry {
	t.Helper()
	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return LogEntry{Event: raw, Plain: json.RawMessage(plain), ObservedAt: int64(at)}
}

// sessionFixture stores alice's side-0 session for a card valid for a day.
func sessionFixture(t *testing.T) (alice, bob nostr.SecretKey, card *nostr.Event, key intent2.Key, now nostr.Timestamp) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	alice, bob = nostr.Generate(), nostr.Generate()
	now = nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card = savedCard(t, alice, iid, now, int64(now)+86400)
	raw, _ := json.Marshal(card)
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
	if err := SaveSession(alice, f); err != nil {
		t.Fatal(err)
	}
	return alice, bob, card, intent2.Key{Intent: card.ID.Hex(), Responder: bob.Public().Hex()}, now
}

// TestReplayMatchedClockIsSigned: accepts buffered before a late respond
// match when the respond arrives, but the 48h Matched window starts at the
// later accept's signed time (01 §3.3 rule 9), the same on both replicas.
func TestReplayMatchedClockIsSigned(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCardExp(t, alice, iid, now, int64(now)+7*86400)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	late := now + 3*86400
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
		Log: []LogEntry{
			entry(t, mustMessage(t, bob, alice.Public(), acc, now+3), acc, now+3),
			entry(t, mustMessage(t, alice, bob.Public(), acc, now+4), acc, now+4),
			entry(t, mustMessage(t, bob, alice.Public(), resp, now+2), resp, late),
		}}
	s, pending, err := Replay(f, 1_800_000_000)
	if err != nil || len(pending) != 0 {
		t.Fatalf("replay: pending %d err %v", len(pending), err)
	}
	if s.State() != intent2.Matched || s.Deadline() != int64(now)+4+48*3600 {
		t.Fatalf("state %v deadline %d, want Matched until the later accept + 48h", s.State(), s.Deadline())
	}
	if st := s.StateAt(int64(late) + 60); st != intent2.Expired {
		t.Fatalf("state a minute after the late match: %v, want Expired", st)
	}
}

func TestTooEarlyAppliesWhenDue(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	ev := mustMessage(t, bob, alice.Public(), body, now+10000)
	if err := AppendEvent(alice, key, ev, []byte(body), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	f, _ := LoadSession(alice, key)
	if s, pending, _ := Replay(f, int64(now+1)); s.State() != intent2.Open || len(pending) != 1 {
		t.Fatalf("too early: state %v pending %d", s.State(), len(pending))
	}
	// Time passes with no new event: the caller's clock brings it due.
	if s, pending, _ := Replay(f, int64(now+10000)); s.State() != intent2.Responded || len(pending) != 0 {
		t.Fatalf("later: state %v pending %d", s.State(), len(pending))
	}
	far := mustMessage(t, bob, alice.Public(), body, now+2*86400)
	if err := AppendEvent(alice, key, far, []byte(body), int64(now+1)); err == nil {
		t.Fatal("event dated two days ahead stored")
	}
}

func TestAppendRejectsForeignAndMismatched(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	carol := nostr.Generate()
	if err := AppendEvent(alice, key, mustMessage(t, carol, alice.Public(), body, now+1), []byte(body), int64(now+1)); err == nil {
		t.Fatal("outsider's event stored")
	}
	other := strings.Replace(body, card.ID.Hex(), strings.Repeat("0", 64), 1)
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), other, now+1), []byte(other), int64(now+1)); err == nil {
		t.Fatal("event for another intent stored")
	}
	ev := mustMessage(t, bob, alice.Public(), body, now+1)
	swapped := strings.Replace(body, `"aa"}`, `"host"}`, 1)
	if err := AppendEvent(alice, key, ev, []byte(swapped), int64(now+1)); err == nil {
		t.Fatal("plain that is not the event's content stored")
	}
	if err := AppendEvent(alice, key, ev, []byte("nope"), int64(now+1)); err == nil {
		t.Fatal("non-JSON plain stored")
	}
	expiring := ev
	expiring.Tags = append(nostr.Tags{}, ev.Tags...)
	expiring.Tags = append(expiring.Tags, nostr.Tag{"expiration", "1700000100"})
	if err := expiring.Sign(bob); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(alice, key, expiring, []byte(body), int64(now+1)); err == nil {
		t.Fatal("expiring message stored")
	}
	if f, _ := LoadSession(alice, key); len(f.Log) != 0 {
		t.Fatalf("rejected events stored: %d", len(f.Log))
	}
	mine := mustMessage(t, alice, bob.Public(), `{"v":2,"type":"withdraw","intent":"`+card.ID.Hex()+`"}`, now+2)
	if err := AppendEvent(alice, key, mine, []byte(`{"v":2,"type":"withdraw","intent":"`+card.ID.Hex()+`"}`), int64(now+2)); err != nil {
		t.Fatalf("own sent message: %v", err)
	}
}

func TestSaveSessionKeepsLog(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	stale, err := LoadSession(alice, key)
	if err != nil {
		t.Fatal(err)
	}
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), body, now+1), []byte(body), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	stale.RevealedSent = true
	if err := SaveSession(alice, stale); err != nil {
		t.Fatal(err)
	}
	stale.RevealedSent = false
	if err := SaveSession(alice, stale); err != nil {
		t.Fatal(err)
	}
	if f, _ := LoadSession(alice, key); len(f.Log) != 1 || !f.RevealedSent {
		t.Fatalf("stale save: log %d revealed_sent %v", len(f.Log), f.RevealedSent)
	}
	moved := stale
	moved.IID = strings.Repeat("cd", 16)
	if err := SaveSession(alice, moved); err == nil {
		t.Fatal("session with another iid saved over the stored one")
	}
}

func TestSaveSessionChecksParty(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice, bob, carol := nostr.Generate(), nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	raw, _ := json.Marshal(savedCard(t, alice, iid, now, int64(now)+3600))
	side0 := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
	if err := SaveSession(carol, side0); err == nil {
		t.Fatal("side 0 saved by someone who is not the intent author")
	}
	wrongIID := side0
	wrongIID.IID = strings.Repeat("cd", 16)
	if err := SaveSession(alice, wrongIID); err == nil {
		t.Fatal("side 0 saved with an iid that is not the card's")
	}
	side1 := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: strings.Repeat("ef", 16)}
	if err := SaveSession(carol, side1); err == nil {
		t.Fatal("side 1 saved by someone who is not the responder")
	}
	if err := SaveSession(bob, side1); err == nil {
		t.Fatal("side 1 saved with no local record for its iid")
	}
	putRecord(t, bob, side1.IID)
	if err := SaveSession(bob, side1); err != nil {
		t.Fatal(err)
	}
	withLog := side0
	withLog.Log = []LogEntry{{ObservedAt: 1}}
	if err := SaveSession(alice, withLog); err == nil {
		t.Fatal("new session saved with a log")
	}
}

func TestSessionLogCap(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	defer func(n int) { maxLog = n }(maxLog)
	maxLog = 2
	// accept before respond waits (ErrRejected): stored, but never applied yet.
	accept := `{"v":2,"type":"accept","intent":"` + card.ID.Hex() + `"}`
	for i := 1; i <= 3; i++ {
		err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), accept, now+nostr.Timestamp(i)), []byte(accept), int64(now)+int64(i))
		if (err != nil) != (i == 3) {
			t.Fatalf("append %d: %v", i, err)
		}
	}
}

func TestNeverApplicableNotStored(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	withdraw := `{"v":2,"type":"withdraw","intent":"` + card.ID.Hex() + `"}`
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), withdraw, now+1), []byte(withdraw), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), withdraw, now+2), []byte(withdraw), int64(now+2)); err == nil {
		t.Fatal("event after the session ended accepted")
	}
	if f, _ := LoadSession(alice, key); len(f.Log) != 1 {
		t.Fatalf("log %d, want 1", len(f.Log))
	}
}

// TestRedeliveredRejectedKeepsOrder: only too-early entries move on
// redelivery; reordering two waiting proposals would change which one wins.
func TestRedeliveredRejectedKeepsOrder(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	prop := func(price string, at nostr.Timestamp) (nostr.Event, string) {
		body := `{"v":2,"type":"propose","intent":"` + card.ID.Hex() + `","terms":{"budget":` + price + `}}`
		return mustMessage(t, alice, bob.Public(), body, at), body
	}
	p1, b1 := prop("1", now+1)
	p2, b2 := prop("2", now+2)
	for _, x := range []struct {
		ev   nostr.Event
		body string
		at   int64
	}{{p1, b1, int64(now + 1)}, {p2, b2, int64(now + 2)}, {p1, b1, int64(now + 3)}} {
		if err := AppendEvent(alice, key, x.ev, []byte(x.body), x.at); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := LoadSession(alice, key)
	if id, _ := rawEventID(f.Log[0].Event); len(f.Log) != 2 || id != p1.ID.Hex() || f.Log[0].ObservedAt != int64(now+1) {
		t.Fatalf("log after redelivery: %d entries, first %s", len(f.Log), id)
	}
}

func TestFullLogStillTakesApplyingEvent(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	defer func(n int) { maxLog = n }(maxLog)
	maxLog = 1
	id := card.ID.Hex()
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), acc, now+1), []byte(acc), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), resp, now+2), []byte(resp), int64(now+2)); err != nil {
		t.Fatalf("applying event refused by a full log: %v", err)
	}
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), resp, now+3), []byte(resp), int64(now+3)); err == nil {
		t.Fatal("non-applying event stored past the log cap")
	}
}

func TestSaveSessionRejectsTooEarlyCard(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	raw, _ := json.Marshal(savedCard(t, alice, iid, now, int64(now)+3600))
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now) - 1000, Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
	if err := SaveSession(alice, f); err == nil {
		t.Fatal("session saved that can never replay")
	}
}

// TestTooEarlyRetriedBeforeLaterEntry: when the clock moves on, a confirm
// that was too early applies before the withdraw that moved the clock, as it
// did for its sender; otherwise one side ends Withdrawn while the other has A
// confirmed.
func TestTooEarlyRetriedBeforeLaterEntry(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCardExp(t, alice, iid, now, int64(now)+86400)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	conf := `{"v":2,"type":"confirm","intent":"` + id + `"}`
	wd := `{"v":2,"type":"withdraw","intent":"` + id + `"}`
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: strings.Repeat("ef", 16),
		Log: []LogEntry{
			entry(t, mustMessage(t, bob, alice.Public(), resp, now+1), resp, now+1),
			entry(t, mustMessage(t, alice, bob.Public(), acc, now+2), acc, now+2),
			entry(t, mustMessage(t, bob, alice.Public(), acc, now+3), acc, now+3),
			entry(t, mustMessage(t, alice, bob.Public(), conf, now+1000), conf, now+10),
			entry(t, mustMessage(t, alice, bob.Public(), wd, now+1001), wd, now+1001),
		}}
	s, _, err := Replay(f, 1_800_000_000)
	if err != nil || s.State() != intent2.Matched || !s.Confirmed(0) {
		t.Fatalf("state %v, A confirmed %v, err %v", s.State(), s.Confirmed(0), err)
	}
}

// TestEarlyConfirmAppliesBeforeDeadline: a confirm too early at its first
// observation applies when it comes due, not when a much later event moves the
// clock past the Matched deadline (the peer is already Confirmed by then).
func TestEarlyConfirmAppliesBeforeDeadline(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	card := mustCardExp(t, alice, strings.Repeat("ab", 16), now, int64(now)+7*86400)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	conf := `{"v":2,"type":"confirm","intent":"` + id + `"}`
	reveal := `{"v":2,"type":"reveal","intent":"` + id + `","fields":{"k":"v"}}`
	late := now + 3*86400
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: strings.Repeat("ef", 16),
		Log: []LogEntry{
			entry(t, mustMessage(t, bob, alice.Public(), resp, now+1), resp, now+1),
			entry(t, mustMessage(t, alice, bob.Public(), acc, now+2), acc, now+2),
			entry(t, mustMessage(t, bob, alice.Public(), acc, now+3), acc, now+3),
			entry(t, mustMessage(t, alice, bob.Public(), conf, now+400), conf, now+4),
			entry(t, mustMessage(t, bob, alice.Public(), conf, now+5), conf, now+5),
		}}
	// No new event, but the clock has passed the moment A's confirm came due.
	if s, _, err := Replay(f, int64(now+200)); err != nil || s.State() != intent2.Confirmed {
		t.Fatalf("time passed: state %v err %v, want Confirmed", s.State(), err)
	}
	// A's reveal arrives days later; the confirm must not be judged at that time.
	f.Log = append(f.Log, entry(t, mustMessage(t, alice, bob.Public(), reveal, late), reveal, late))
	s, _, err := Replay(f, int64(late))
	if err != nil || s.State() != intent2.Confirmed || s.Revealed(0) == nil {
		t.Fatalf("state %v revealed %v err %v, want Confirmed with A's reveal", s.State(), s.Revealed(0), err)
	}
}

func TestCreateSessionPeerLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	raw, _ := json.Marshal(savedCard(t, alice, iid, now, int64(now)+3600))
	mk := func(peer nostr.SecretKey) SessionFile {
		return SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
			Peer: peer.Public().Hex(), Responder: peer.Public().Hex(), IID: iid}
	}
	bob, carol, dave := nostr.Generate(), nostr.Generate(), nostr.Generate()
	if err := CreateSession(alice, mk(bob), 2); err != nil {
		t.Fatal(err)
	}
	if err := CreateSession(alice, mk(bob), 2); !errors.Is(err, os.ErrExist) {
		t.Fatalf("existing session: %v, want os.ErrExist", err)
	}
	if err := CreateSession(alice, mk(carol), 2); err != nil {
		t.Fatal(err)
	}
	if err := CreateSession(alice, mk(dave), 2); !errors.Is(err, ErrPeerLimit) {
		t.Fatalf("third peer: %v, want ErrPeerLimit", err)
	}
}

func TestSessionOnReservedIIDRefused(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	if err := ReserveIID(alice, recordFor(alice, iid, now, int64(now)+3600, ""), int64(now)); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(mustCard(t, alice, iid, now))
	f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
	if err := CreateSession(alice, f, 0); err == nil {
		t.Fatal("session created on a reservation")
	}
}

// TestDueAtExactlyNow: an entry is due once now >= created_at - MaxClockSkew,
// which is when Apply first accepts it.
func TestDueAtExactlyNow(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), body, now+1000), []byte(body), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	f, _ := LoadSession(alice, key)
	if s, _, _ := Replay(f, int64(now+1000-social.MaxClockSkew)); s.State() != intent2.Responded {
		t.Fatalf("state %v at the due second, want Responded", s.State())
	}
}
