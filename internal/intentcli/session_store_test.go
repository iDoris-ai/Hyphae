package intentcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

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
	respondBody := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"k":"v"},"via":"agent"}`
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

	propABody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"price":1}}`
	propBBody := `{"v":2,"type":"propose","intent":"` + id + `","terms":{"price":2}}`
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

// TestReplayClockStartsAtUnblock: accepts buffered before a late respond
// match when the respond arrives, so the 48h Matched window starts then.
func TestReplayClockStartsAtUnblock(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCardExp(t, alice, iid, now, int64(now)+7*86400)
	raw, _ := json.Marshal(card)
	id := card.ID.Hex()
	acc := `{"v":2,"type":"accept","intent":"` + id + `"}`
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"k":"v"},"via":"agent"}`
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
	if st := s.StateAt(int64(late) + 60); st != intent2.Matched {
		t.Fatalf("state a minute after the match: %v, want Matched", st)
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
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"k":"v"},"via":"agent"}`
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
	resp := `{"v":2,"type":"respond","intent":"` + id + `","fields":{"k":"v"},"via":"agent"}`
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
