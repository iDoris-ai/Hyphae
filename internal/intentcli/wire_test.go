package intentcli

import (
	"bytes"
	"strings"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
)

func TestCardAndMessageRoundTrip(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	body := []byte(`{"v":2,"type":"intent","category":"meal","pv":1,"summary":"hotpot","expires_at":1700003600,"via":"agent"}`)
	card, err := BuildCard(alice.Hex(), iid, body, "meal", 1_700_003_600, now)
	if err != nil {
		t.Fatal(err)
	}
	if card.Kind != wireevent.Kind30078 || card.Tags.Find("p") != nil || card.Tags.Find("z") != nil {
		t.Fatalf("card tags: %v", card.Tags)
	}
	if got := card.Tags.Find("d"); got == nil || got[1] != cardD(alice, iid) || strings.Contains(got[1], iid) {
		t.Fatalf("d tag %v", got)
	}
	if got := card.Tags.Find("t"); got == nil || got[1] != "meal" {
		t.Fatalf("t tag %v", got)
	}
	if got := card.Tags.Find("expiration"); got == nil || got[1] != "1700003600" {
		t.Fatalf("expiration %v", got)
	}
	opened, err := OpenCard(card)
	if err != nil {
		t.Fatal(err)
	}
	if opened.ID != card.ID.Hex() || opened.Author != alice.Public().Hex() || opened.CreatedAt != int64(now) || !bytes.Equal(opened.Content, body) {
		t.Fatalf("card envelope: %+v", opened)
	}

	msgBody := []byte(`{"v":2,"type":"respond","intent":"` + card.ID.Hex() + `","fields":{"k":"v"},"via":"agent"}`)
	msg, err := BuildMessage(bob.Hex(), alice.Public(), msgBody, now+1)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Tags.Find("z") != nil || msg.Content == string(msgBody) {
		t.Fatal("message was not left as uncompressed ciphertext")
	}
	if d := msg.Tags.Find("d"); d == nil || !strings.HasPrefix(d[1], wireevent.MessageDPrefix) {
		t.Fatalf("message d tag %v", d)
	}
	got, err := OpenMessage(msg, alice.Hex())
	if err != nil {
		t.Fatal(err)
	}
	if got.Author != bob.Public().Hex() || !bytes.Equal(got.Content, msgBody) {
		t.Fatalf("message envelope: %+v", got)
	}
	if _, err := OpenMessage(msg, bob.Hex()); err == nil {
		t.Fatal("sender opened a message addressed to someone else")
	}
	tampered := *msg
	tampered.Sig[0] ^= 0xff
	if _, err := OpenMessage(&tampered, alice.Hex()); err == nil {
		t.Fatal("tampered signature opened")
	}
	cardTampered := *card
	cardTampered.Sig[0] ^= 0xff
	if _, err := OpenCard(&cardTampered); err == nil {
		t.Fatal("tampered card opened")
	}
}

func TestOversizeRejected(t *testing.T) {
	alice := nostr.Generate()
	now := nostr.Timestamp(1_700_000_000)
	big := bytes.Repeat([]byte("x"), social.MaxContentBytes+1)
	if _, err := BuildCard(alice.Hex(), strings.Repeat("cd", 16), big, "meal", int64(now)+10, now); err == nil {
		t.Fatal("oversize card built")
	}
	if _, err := BuildMessage(alice.Hex(), nostr.Generate().Public(), big, now); err == nil {
		t.Fatal("oversize message built")
	}
	body := bytes.Repeat([]byte("y"), social.MaxContentBytes+1)
	ev := &nostr.Event{
		Kind: wireevent.Kind30078, CreatedAt: now, PubKey: alice.Public(), Content: string(body),
		Tags: nostr.Tags{
			{"c", wireevent.IntentCategory}, {"v", wireevent.IntentVersion},
			{"d", wireevent.IntentDPrefix + strings.Repeat("cd", 16)},
			{"t", "meal"}, {"expiration", "1700000010"},
		},
	}
	if err := ev.Sign(alice); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenCard(ev); err == nil {
		t.Fatal("oversize card opened")
	}
}

func TestFiltersAndPublishGuard(t *testing.T) {
	card := CardFilter("trade", 20)
	if card.Limit != 20 || card.Tags["c"][0] != wireevent.IntentCategory || card.Tags["t"][0] != "trade" || card.Tags["v"][0] != wireevent.IntentVersion {
		t.Fatalf("card filter %+v", card)
	}
	msg := MessageFilter(strings.Repeat("a", 64), 50, 7)
	if msg.Since != 50 || msg.Limit != 7 || msg.Tags["p"][0] != strings.Repeat("a", 64) {
		t.Fatalf("message filter %+v", msg)
	}
	if _, err := Publish(t.Context(), nil, nostr.Event{}); err == nil {
		t.Fatal("publish with no relays")
	}
	if _, err := BuildCard("not-a-key", strings.Repeat("ab", 16), []byte("{}"), "meal", 10, 1); err == nil {
		t.Fatal("bad secret key built a card")
	}
}

// signedCard signs a card with arbitrary tags, bypassing BuildCard's checks.
func signedCard(t *testing.T, sk nostr.SecretKey, body string, extra ...nostr.Tag) *nostr.Event {
	t.Helper()
	ev := &nostr.Event{Kind: wireevent.Kind30078, CreatedAt: 1_700_000_000, PubKey: sk.Public(), Content: body,
		Tags: append(nostr.Tags{{"c", wireevent.IntentCategory}, {"v", wireevent.IntentVersion},
			{"d", cardD(sk, strings.Repeat("ab", 16))}}, extra...)}
	if err := ev.Sign(sk); err != nil {
		t.Fatal(err)
	}
	return ev
}

func TestOpenCardChecksNIP40AndTags(t *testing.T) {
	alice := nostr.Generate()
	body := `{"v":2,"type":"intent","category":"meal","pv":1,"summary":"hotpot","expires_at":1700003600,"via":"agent"}`
	if _, err := OpenCard(signedCard(t, alice, body, nostr.Tag{"t", "meal"}, nostr.Tag{"expiration", "1700003600"})); err != nil {
		t.Fatalf("good card: %v", err)
	}
	bad := map[string][]nostr.Tag{
		"no expiration":        {{"t", "meal"}},
		"two expirations":      {{"t", "meal"}, {"expiration", "1700003600"}, {"expiration", "1800000000"}},
		"malformed expiration": {{"t", "meal"}, {"expiration", "abc"}},
		"later expiration":     {{"t", "meal"}, {"expiration", "1800000000"}},
		"no t":                 {{"expiration", "1700003600"}},
		"two t":                {{"t", "meal"}, {"t", "date"}, {"expiration", "1700003600"}},
		"t not the category":   {{"t", "date"}, {"expiration", "1700003600"}},
	}
	for name, tags := range bad {
		if _, err := OpenCard(signedCard(t, alice, body, tags...)); err == nil {
			t.Errorf("%s: card opened", name)
		}
	}
	if _, err := OpenCard(signedCard(t, alice, `{"v":2,"type":"withdraw","intent":"`+strings.Repeat("a", 64)+`"}`,
		nostr.Tag{"t", "meal"}, nostr.Tag{"expiration", "1700003600"})); err == nil {
		t.Error("non-intent body opened as a card")
	}
}

func TestBuildCardRejectsBadTimesAndMismatch(t *testing.T) {
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	body := []byte(`{"v":2,"type":"intent","category":"meal","pv":1,"summary":"hotpot","expires_at":1700003600,"via":"agent"}`)
	if _, err := BuildCard(alice.Hex(), iid, body, "meal", 1_700_003_600, 1_700_003_600); err == nil {
		t.Error("card built that is already expired")
	}
	if _, err := BuildCard(alice.Hex(), iid, body, "trade", 1_700_003_600, 1_700_000_000); err == nil {
		t.Error("card built with a t tag that is not the body's category")
	}
	if _, err := BuildCard(alice.Hex(), iid, body, "meal", 1_700_007_200, 1_700_000_000); err == nil {
		t.Error("card built with an expiration that is not the body's expires_at")
	}
}

func TestOpenMessageStrictRecipientAndNoExpiry(t *testing.T) {
	alice, bob := nostr.Generate(), nostr.Generate()
	msg, err := BuildMessage(bob.Hex(), alice.Public(), []byte(`{"v":2,"type":"withdraw","intent":"`+strings.Repeat("a", 64)+`"}`), 1_700_000_000)
	if err != nil {
		t.Fatal(err)
	}
	resign := func(edit func(nostr.Tags) nostr.Tags) *nostr.Event {
		ev := *msg
		ev.Tags = edit(append(nostr.Tags{}, msg.Tags...))
		if err := ev.Sign(bob); err != nil {
			t.Fatal(err)
		}
		return &ev
	}
	upper := resign(func(tags nostr.Tags) nostr.Tags {
		tags[0] = nostr.Tag{"p", strings.ToUpper(alice.Public().Hex())}
		return tags
	})
	if _, err := OpenMessage(upper, alice.Hex()); err == nil {
		t.Error("message with an uppercase p opened")
	}
	expiring := resign(func(tags nostr.Tags) nostr.Tags { return append(tags, nostr.Tag{"expiration", "1700000100"}) })
	if _, err := OpenMessage(expiring, alice.Hex()); err == nil {
		t.Error("message with an expiration opened")
	}
}

func TestLatestKeepsNewestPerAddress(t *testing.T) {
	alice := nostr.Generate()
	at := func(ts nostr.Timestamp, d string) nostr.Event {
		ev := nostr.Event{Kind: wireevent.Kind30078, CreatedAt: ts, PubKey: alice.Public(),
			Tags: nostr.Tags{{"c", wireevent.IntentCategory}, {"v", wireevent.IntentVersion}, {"d", d}}}
		if err := ev.Sign(alice); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	x, y := wireevent.IntentDPrefix+strings.Repeat("a", 32), wireevent.IntentDPrefix+strings.Repeat("b", 32)
	old, newer, other := at(10, x), at(20, x), at(5, y)
	forged := at(30, x)
	forged.Sig[0] ^= 0xff
	got := latest(nostr.Filter{}, []nostr.Event{newer, forged, old, other, newer})
	if len(got) != 2 || got[0].ID != newer.ID || got[1].ID != other.ID {
		t.Fatalf("latest: %v", got)
	}
	tieA, tieB := at(40, x), at(40, x)
	tieB.Tags = append(tieB.Tags, nostr.Tag{"n", "1"})
	if err := tieB.Sign(alice); err != nil {
		t.Fatal(err)
	}
	want := tieA
	if tieB.ID.Hex() < tieA.ID.Hex() {
		want = tieB
	}
	if got := latest(nostr.Filter{}, []nostr.Event{tieA, tieB}); len(got) != 1 || got[0].ID != want.ID {
		t.Fatalf("tie: %v, want lower id %s", got, want.ID.Hex())
	}
	if got := latest(nostr.Filter{Kinds: []nostr.Kind{1}}, []nostr.Event{newer}); len(got) != 0 {
		t.Fatal("event not matching the filter kept")
	}
	msg := func(ts nostr.Timestamp) nostr.Event {
		ev := nostr.Event{Kind: wireevent.Kind30078, CreatedAt: ts, PubKey: alice.Public(), Tags: nostr.Tags{
			{"p", strings.Repeat("b", 64)}, {"c", wireevent.IntentCategory}, {"v", wireevent.IntentVersion},
			{"d", wireevent.MessageDPrefix + strings.Repeat("ab", 8)}}}
		if err := ev.Sign(alice); err != nil {
			t.Fatal(err)
		}
		return ev
	}
	m1, m2 := msg(10), msg(20)
	notCard := at(50, x)
	notCard.Tags = append(notCard.Tags, nostr.Tag{"p", strings.Repeat("a", 64)})
	if err := notCard.Sign(alice); err != nil {
		t.Fatal(err)
	}
	// The newer event at the card address is no card: the stale card must not stand in.
	if got := latest(nostr.Filter{}, []nostr.Event{newer, notCard}); len(got) != 0 {
		t.Fatalf("stale card kept behind its replacement: %d", len(got))
	}
	if got := latest(nostr.Filter{Tags: nostr.TagMap{"p": {strings.Repeat("c", 64)}}}, []nostr.Event{newer, notCard}); len(got) != 0 {
		t.Fatalf("stale card kept when its replacement does not match the filter: %d", len(got))
	}
	if got := latest(nostr.Filter{}, []nostr.Event{m1, m2}); len(got) != 2 {
		t.Fatalf("messages collapsed by d: %d", len(got))
	}
}
