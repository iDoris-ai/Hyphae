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
	if got := card.Tags.Find("d"); got == nil || got[1] != wireevent.IntentDPrefix+iid {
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
