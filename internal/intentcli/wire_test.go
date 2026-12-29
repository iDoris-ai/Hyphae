package intentcli

import (
	"bytes"
	"strings"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
)

func TestCardRoundTrip(t *testing.T) {
	alice := nostr.Generate()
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

func TestCardFilterAndPublishGuard(t *testing.T) {
	card := CardFilter("trade", 20)
	if card.Limit != 20 || card.Tags["c"][0] != wireevent.IntentCategory || card.Tags["t"][0] != "trade" || card.Tags["v"][0] != wireevent.IntentVersion {
		t.Fatalf("card filter %+v", card)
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
