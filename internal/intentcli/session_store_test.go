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
	s, err := Replay(loaded, 1_800_000_000)
	if err != nil || s.State() != intent2.Responded {
		t.Fatalf("replay: state %v err %v", s.State(), err)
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
	s, err := Replay(f, 1_800_000_000)
	if err != nil || s.State() != intent2.Matched {
		t.Fatalf("out of order: state %v err %v", s.State(), err)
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
	s, err = Replay(f, 1_800_000_000)
	if err != nil || s.State() != intent2.Proposing {
		t.Fatalf("void replay: state %v err %v", s.State(), err)
	}
	got, _, _, ok := s.CurrentProposal()
	if !ok || got != propA.ID.Hex() {
		t.Fatalf("current proposal %s ok %v, want %s", got, ok, propA.ID.Hex())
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
	s, err := Replay(f, 1_800_000_000)
	if err != nil {
		t.Fatal(err)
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
	if s, _ := Replay(f, int64(now+1)); s.State() != intent2.Open {
		t.Fatalf("too early: state %v", s.State())
	}
	// Time passes with no new event: the caller's clock brings it due.
	if s, _ := Replay(f, int64(now+10000)); s.State() != intent2.Responded {
		t.Fatalf("later: state %v", s.State())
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

// TestRefusedEventsAreKept: an event the session refuses now is still stored,
// so a later fold of the whole set can use it.
func TestRefusedEventsAreKept(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	withdraw := `{"v":2,"type":"withdraw","intent":"` + card.ID.Hex() + `"}`
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), withdraw, now+1), []byte(withdraw), int64(now+1)); err != nil {
		t.Fatal(err)
	}
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), withdraw, now+2), []byte(withdraw), int64(now+2)); err != nil {
		t.Fatalf("event after the session ended: %v", err)
	}
	if f, _ := LoadSession(alice, key); len(f.Log) != 2 {
		t.Fatalf("log %d, want 2", len(f.Log))
	}
}

// TestRedeliveredRejectedKeepsOrder: a redelivered event ID changes nothing.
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

// TestFullLogKeepsCanonicalEarliest: a full log keeps each author's
// canonically earliest events whatever the arrival order, so replicas still
// agree, and a peer's flood never pushes out my own events.
func TestFullLogKeepsCanonicalEarliest(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	defer func(n int) { maxLog = n }(maxLog)
	maxLog = 1
	id := card.ID.Hex()
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	mine := mustMessage(t, alice, bob.Public(), acc, now+5)
	early := mustMessage(t, bob, alice.Public(), acc, now+1)
	for _, x := range []struct {
		ev   nostr.Event
		body string
		ok   bool
	}{
		{mine, acc, true},
		{mustMessage(t, bob, alice.Public(), resp, now+2), resp, true},
		{early, acc, true}, // earlier: replaces bob's later entry
		{mustMessage(t, bob, alice.Public(), resp, now+3), resp, false},
	} {
		if err := AppendEvent(alice, key, x.ev, []byte(x.body), int64(now+9)); (err == nil) != x.ok {
			t.Fatalf("append %s: %v", x.body, err)
		}
	}
	f, _ := LoadSession(alice, key)
	if len(f.Log) != 2 || mustID(t, f.Log[0].Event) != mine.ID.Hex() || mustID(t, f.Log[1].Event) != early.ID.Hex() {
		t.Fatalf("log %d entries, want mine and bob's earliest", len(f.Log))
	}
}

func mustID(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	id, err := rawEventID(raw)
	if err != nil {
		t.Fatal(err)
	}
	return id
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
	s, err := Replay(f, 1_800_000_000)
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
	// meal has no reveal-only field, so the late message is a disclose (also accepted in Confirmed).
	reveal := `{"v":2,"type":"disclose","intent":"` + id + `","round":1,"fields":{"split":"aa"}}`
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
	if s, err := Replay(f, int64(now+200)); err != nil || s.State() != intent2.Confirmed {
		t.Fatalf("time passed: state %v err %v, want Confirmed", s.State(), err)
	}
	// A's late disclose arrives days later; the confirm must not be judged at that time.
	f.Log = append(f.Log, entry(t, mustMessage(t, alice, bob.Public(), reveal, late), reveal, late))
	s, err := Replay(f, int64(late))
	if err != nil || s.State() != intent2.Confirmed || s.View(0)["split"] != "aa" {
		t.Fatalf("state %v view %v err %v, want Confirmed with A's late disclose", s.State(), s.View(0), err)
	}
}

func TestCreateSessionPeerLimit(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	oldNow := nowFn // only live sessions count, so the clock must be inside the card's life
	nowFn = func() int64 { return int64(now) }
	t.Cleanup(func() { nowFn = oldNow })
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
	if s, _ := Replay(f, int64(now+1000-social.MaxClockSkew)); s.State() != intent2.Responded {
		t.Fatalf("state %v at the due second, want Responded", s.State())
	}
}

// TestAppendAnyOrderConverges: the store keeps events the session refuses
// when they arrive (a confirm after the session ended, an in-time decline
// observed after the deadline), so every arrival order replays to one state.
func TestAppendAnyOrderConverges(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCardExp(t, alice, iid, now, int64(now)+7*86400)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	body := func(typ, extra string) string {
		return `{"v":2,"type":"` + typ + `","intent":"` + id + `"` + extra + `}`
	}
	type ev struct {
		ev   nostr.Event
		body string
	}
	msg := func(sk nostr.SecretKey, typ, extra string, at nostr.Timestamp) ev {
		to := bob.Public()
		if sk == bob {
			to = alice.Public()
		}
		b := body(typ, extra)
		return ev{mustMessage(t, sk, to, b, at), b}
	}
	matched := []ev{msg(bob, "respond", `,"fields":{"split":"aa"},"via":"agent"`, now+1),
		msg(bob, "accept", "", now+2), msg(alice, "accept", "", now+3)}
	cases := []struct {
		name string
		evs  []ev
		want intent2.State
	}{
		{"decline before own confirm", append(matched[:3:3], msg(alice, "decline", `,"code":"human"`, now+4),
			msg(alice, "confirm", "", now+5), msg(bob, "confirm", "", now+5)), intent2.Declined},
		{"in-time decline seen late", append(matched[:3:3], msg(bob, "decline", `,"code":"human"`, now+3600),
			msg(alice, "confirm", "", now+3601), msg(bob, "confirm", "", now+3601)), intent2.Declined},
	}
	late := int64(now) + 3*86400 // every event observed after the Matched deadline
	for _, c := range cases {
		for _, rev := range []bool{false, true} {
			t.Setenv("HOME", t.TempDir())
			if savedCard(t, alice, iid, now, int64(now)+7*86400).ID.Hex() != id {
				t.Fatal("card ID changed")
			}
			f := SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
				Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid}
			if err := SaveSession(alice, f); err != nil {
				t.Fatal(err)
			}
			key := intent2.Key{Intent: id, Responder: bob.Public().Hex()}
			for i := range c.evs {
				e := c.evs[i]
				if rev {
					e = c.evs[len(c.evs)-1-i]
				}
				if err := AppendEvent(alice, key, e.ev, []byte(e.body), late); err != nil {
					t.Fatalf("%s: append: %v", c.name, err)
				}
			}
			f, _ = LoadSession(alice, key)
			if s, err := Replay(f, late); err != nil || s.State() != c.want || len(f.Log) != len(c.evs) {
				t.Fatalf("%s reversed=%v: state %v log %d err %v", c.name, rev, s.State(), len(f.Log), err)
			}
		}
	}
}

// TestReplayKeepsOwnMessagesWhenClockStepsBack: my own signed message stays in
// the fold when my clock later reads earlier than it (#455 B1), on either
// side; a peer message dated after my latest one still waits.
func TestReplayKeepsOwnMessagesWhenClockStepsBack(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	id := card.ID.Hex()
	withdraw := `{"v":2,"type":"withdraw","intent":"` + id + `"}`
	at := now + 1000
	if err := AppendEvent(alice, key, mustMessage(t, alice, bob.Public(), withdraw, at), []byte(withdraw), int64(at)); err != nil {
		t.Fatal(err)
	}
	f, _ := LoadSession(alice, key)
	for _, clock := range []int64{int64(at), int64(at) - social.MaxClockSkew - 1, int64(now)} {
		if s, err := Replay(f, clock); err != nil || s.State() != intent2.Withdrawn {
			t.Fatalf("side 0, clock %d: state %v (%v), want Withdrawn", clock, s.State(), err)
		}
	}

	// Side 1: bob responds at T; a peer withdraw just after T is not yet due.
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"split":"aa"},"via":"agent"}`
	entry := func(ev nostr.Event, body string) LogEntry {
		raw, _ := json.Marshal(ev)
		return LogEntry{Event: raw, Plain: json.RawMessage(body), ObservedAt: int64(now)}
	}
	side1 := SessionFile{Intent: f.Intent, IntentObservedAt: int64(now), Side: 1,
		Peer: alice.Public().Hex(), Responder: bob.Public().Hex(), IID: f.IID,
		Log: []LogEntry{entry(mustMessage(t, bob, alice.Public(), resp, at), resp)}}
	back := int64(now)
	if s, err := Replay(side1, back); err != nil || s.State() != intent2.Responded {
		t.Fatalf("side 1: state %v (%v), want Responded", s.State(), err)
	}
	side1.Log = append(side1.Log, entry(mustMessage(t, alice, bob.Public(), withdraw, at+1), withdraw))
	if s, _ := Replay(side1, back); s.State() != intent2.Responded {
		t.Fatalf("side 1: peer withdraw dated after my respond applied early: %v", s.State())
	}
	if s, _ := Replay(side1, int64(at)+1); s.State() != intent2.Withdrawn {
		t.Fatalf("side 1: peer withdraw not applied once due: %v", s.State())
	}
}

// TestReloadAfterGateSeesEviction: a full log that swaps one entry for
// another keeps its length and may keep the fold, so the gate's recheck must
// still see that the log changed (#455 N4).
func TestReloadAfterGateSeesEviction(t *testing.T) {
	alice, bob, card, key, now := sessionFixture(t)
	defer func(n int) { maxLog = n }(maxLog)
	maxLog = 1
	defer func(f func() int64) { nowFn = f }(nowFn)
	nowFn = func() int64 { return int64(now + 10) }
	resp := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"split":"aa"},"via":"agent"}`
	if err := AppendEvent(alice, key, mustMessage(t, bob, alice.Public(), resp, now+3), []byte(resp), int64(now+3)); err != nil {
		t.Fatal(err)
	}
	f, shown, err := loadSessionState(alice, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reloadAfterGate(alice, key, shown, f.Log); err != nil {
		t.Fatalf("unchanged session refused: %v", err)
	}
	added, evicted, err := appendEvent(alice, key, mustMessage(t, bob, alice.Public(), resp, now+2), []byte(resp), int64(now+4), nil)
	if err != nil || !added || !evicted {
		t.Fatalf("evicting append: added=%v evicted=%v err=%v", added, evicted, err)
	}
	if g, s, _ := loadSessionState(alice, key); len(g.Log) != len(f.Log) || s.State() != shown.State() {
		t.Fatalf("fixture: log %d state %v, want same length and state", len(g.Log), s.State())
	}
	if _, err := reloadAfterGate(alice, key, shown, f.Log); err == nil || !strings.Contains(err.Error(), "session changed") {
		t.Fatalf("eviction between load and reload not seen: %v", err)
	}
}

// TestCreateSessionRefusesWithdrawn: the store rechecks the withdrawal under
// its lock, so a withdraw that ran after route's check still wins; a session
// that already exists keeps working.
func TestCreateSessionRefusesWithdrawn(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	raw, _ := json.Marshal(savedCard(t, alice, iid, now, int64(now)+3600))
	mk := func(peer nostr.SecretKey) SessionFile {
		return SessionFile{Intent: raw, IntentObservedAt: int64(now), Side: 0,
			Peer: peer.Public().Hex(), Responder: peer.Public().Hex(), IID: iid}
	}
	bob, carol := nostr.Generate(), nostr.Generate()
	if err := CreateSession(alice, mk(bob), 0); err != nil {
		t.Fatal(err)
	}
	if err := MarkWithdrawn(alice, iid, int64(now+1)); err != nil {
		t.Fatal(err)
	}
	if err := CreateSession(alice, mk(carol), 0); err == nil || !strings.Contains(err.Error(), "withdrawn") {
		t.Fatalf("new session on a withdrawn intent: %v", err)
	}
	if err := SaveSession(alice, mk(bob)); err != nil {
		t.Fatalf("existing session after withdraw: %v", err)
	}
}
