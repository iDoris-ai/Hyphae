package intentcli

import (
	"bytes"
	"encoding/json"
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
	me := alice.Public().Hex()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCard(t, alice, iid, now)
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
	body := `{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"k":"v"},"via":"agent"}`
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
	if string(loaded.Log[0].Plain) != body || loaded.Log[0].Event == nil {
		t.Fatalf("stored plain %+v", loaded.Log[0])
	}
	sessions, err := ListSessions(me)
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions %d %v", len(sessions), err)
	}
	s, pending, err := Replay(loaded)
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
	s, pending, err := Replay(f)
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
	s, pending, err = Replay(f)
	if err != nil || len(pending) != 0 || s.State() != intent2.Proposing {
		t.Fatalf("void replay: state %v pending %d err %v", s.State(), len(pending), err)
	}
	got, _, _, ok := s.CurrentProposal()
	if !ok || got != propA.ID.Hex() {
		t.Fatalf("current proposal %s ok %v, want %s", got, ok, propA.ID.Hex())
	}
}

func TestPendingCap(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ef", 16)
	card := mustCard(t, alice, iid, now)
	raw, _ := json.Marshal(card)
	me := alice.Public().Hex()
	f := SessionFile{
		Intent: raw, IntentObservedAt: int64(now), Side: 0,
		Peer: bob.Public().Hex(), Responder: bob.Public().Hex(), IID: iid,
	}
	if err := SaveSession(me, f); err != nil {
		t.Fatal(err)
	}
	key := intent2.Key{Intent: card.ID.Hex(), Responder: bob.Public().Hex()}
	body := `{"v":2,"type":"disclose","intent":"` + card.ID.Hex() + `","round":1,"fields":{"k":"v"}}`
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
