// Package intentcli is the intent-protocol v2 wire format and local store.
package intentcli

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/relayquery"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
)

const publishTimeout = 5 * time.Second

// BuildCard signs a public intent card. Content is the plaintext body, which
// must already be the projected public intent (01 §3.2): it goes on line as is.
// Tags are c, v, d=cardD(iid), t=<category> and expiration=<expiresAt>
// (NIP-40); t and expiration must equal the body's category and expires_at.
// The d tag is stable per iid, so signing again replaces the published card on
// relays: to retry a publish, resend the stored event instead.
func BuildCard(sk, iid string, body []byte, category string, expiresAt int64, now nostr.Timestamp) (*nostr.Event, error) {
	key, err := common.ParseSecretKey(sk)
	if err != nil {
		return nil, err
	}
	if !hexChars(iid, 32) {
		return nil, errors.New("intent wire: iid must be 32 lowercase hex characters")
	}
	if now <= 0 || expiresAt <= int64(now) {
		return nil, errors.New("intent wire: card needs a positive time and an expiration after it")
	}
	if len(body) > social.MaxContentBytes {
		return nil, fmt.Errorf("intent wire: card body is %d bytes", len(body))
	}
	ev := &nostr.Event{
		Kind: wireevent.Kind30078, CreatedAt: now, PubKey: key.Public(), Content: string(body),
		Tags: nostr.Tags{
			{"c", wireevent.IntentCategory},
			{"v", wireevent.IntentVersion},
			{"d", cardD(key, iid)},
			{"t", category},
			{"expiration", strconv.FormatInt(expiresAt, 10)},
		},
	}
	if err := ev.Sign(key); err != nil {
		return nil, fmt.Errorf("intent wire: sign: %w", err)
	}
	if _, err := OpenCard(ev); err != nil {
		return nil, err
	}
	return ev, nil
}

// cardD is the card's NIP-33 d tag for iid: stable, so a republished card
// replaces the old one, but keyed by the author's secret so the local iid
// never goes on line (01 §3.4).
func cardD(key nostr.SecretKey, iid string) string {
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte("hyphae-intent-d:" + iid))
	return wireevent.IntentDPrefix + hex.EncodeToString(mac.Sum(nil)[:16])
}

// BuildMessage signs a session message to peer. The body is NIP-44 encrypted
// and never compressed. Tags are p, c, v and a fresh agent-message d tag.
func BuildMessage(sk string, peer nostr.PubKey, body []byte, now nostr.Timestamp) (*nostr.Event, error) {
	key, err := common.ParseSecretKey(sk)
	if err != nil {
		return nil, err
	}
	if len(body) > social.MaxContentBytes {
		return nil, fmt.Errorf("intent wire: message body is %d bytes", len(body))
	}
	content, err := crypto.EncryptMessage(string(body), key, peer)
	if err != nil {
		return nil, fmt.Errorf("intent wire: encrypt: %w", err)
	}
	d, err := messaging.NewAgentMessageDTag(content, now)
	if err != nil {
		return nil, err
	}
	ev := &nostr.Event{
		Kind: wireevent.Kind30078, CreatedAt: now, PubKey: key.Public(), Content: content,
		Tags: nostr.Tags{
			{"p", peer.Hex()},
			{"c", wireevent.IntentCategory},
			{"v", wireevent.IntentVersion},
			{"d", d},
		},
	}
	if err := ev.Sign(key); err != nil {
		return nil, fmt.Errorf("intent wire: sign: %w", err)
	}
	return ev, nil
}

// OpenCard checks a signed intent card and returns its plaintext envelope.
// The body must parse as an intent, and the card needs exactly one t and one
// expiration tag equal to its category and expires_at, so relay filtering and
// NIP-40 deletion follow the signed body. Expiry against the clock is the
// caller's: it uses expires_at.
func OpenCard(ev *nostr.Event) (social.Envelope, error) {
	if err := signedIntent(ev, wireevent.ClassIntentCard); err != nil {
		return social.Envelope{}, err
	}
	env, err := envelopeOf(ev, ev.Content)
	if err != nil {
		return social.Envelope{}, err
	}
	t, terr := oneTag(ev.Tags, "t")
	exp, eerr := oneTag(ev.Tags, "expiration")
	msg, perr := intent2.Parse(env)
	if err := errors.Join(terr, eerr, perr); err != nil {
		return social.Envelope{}, fmt.Errorf("intent wire: card: %w", err)
	}
	b, ok := msg.Body.(*intent2.Intent)
	if !ok || t != b.Category || exp != strconv.FormatInt(b.ExpiresAt, 10) {
		return social.Envelope{}, errors.New("intent wire: card t/expiration tags must equal the body's category/expires_at")
	}
	return env, nil
}

func oneTag(tags nostr.Tags, name string) (string, error) {
	var out []string
	for _, tag := range tags {
		if len(tag) > 0 && tag[0] == name {
			if len(tag) != 2 {
				return "", fmt.Errorf("malformed %s tag", name)
			}
			out = append(out, tag[1])
		}
	}
	if len(out) != 1 {
		return "", fmt.Errorf("need exactly one %s tag", name)
	}
	return out[0], nil
}

// OpenMessage checks a signed intent message addressed to sk, decrypts it,
// and returns the plaintext envelope.
func OpenMessage(ev *nostr.Event, sk string) (social.Envelope, error) {
	if err := signedIntent(ev, wireevent.ClassIntentMsg); err != nil {
		return social.Envelope{}, err
	}
	key, err := common.ParseSecretKey(sk)
	if err != nil {
		return social.Envelope{}, err
	}
	if p := ev.Tags.Find("p"); p == nil || p[1] != key.Public().Hex() {
		return social.Envelope{}, errors.New("intent wire: message is for someone else")
	}
	plain, err := crypto.DecryptMessage(ev.Content, key, ev.PubKey)
	if err != nil {
		return social.Envelope{}, fmt.Errorf("intent wire: decrypt: %w", err)
	}
	return envelopeOf(ev, plain)
}

// CardFilter selects public intent cards of one category.
func CardFilter(category string, limit int) nostr.Filter {
	return nostr.Filter{
		Kinds: []nostr.Kind{wireevent.Kind30078}, Limit: limit,
		Tags: nostr.TagMap{
			"c": {wireevent.IntentCategory},
			"v": {wireevent.IntentVersion},
			"t": {category},
		},
	}
}

// MessageFilter selects intent messages addressed to meHex since the given time.
func MessageFilter(meHex string, since nostr.Timestamp, limit int) nostr.Filter {
	return nostr.Filter{
		Kinds: []nostr.Kind{wireevent.Kind30078}, Since: since, Limit: limit,
		Tags: nostr.TagMap{
			"c": {wireevent.IntentCategory},
			"v": {wireevent.IntentVersion},
			"p": {meHex},
		},
	}
}

// Publish sends ev to each relay. Each attempt is bounded by 5s, connect
// included. okRelays are the relays that accepted it. err is set only when
// none did.
func Publish(ctx context.Context, relays []string, ev nostr.Event) ([]string, error) {
	if len(relays) == 0 {
		return nil, errors.New("intent wire: no relays")
	}
	var ok, fails []string
	for _, url := range relays {
		if err := publishOne(ctx, url, ev); err != nil {
			fails = append(fails, url+": "+err.Error())
			continue
		}
		ok = append(ok, url)
	}
	if len(ok) == 0 {
		return nil, fmt.Errorf("intent wire: publish failed: %s", strings.Join(fails, "; "))
	}
	return ok, nil
}

func publishOne(ctx context.Context, url string, ev nostr.Event) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	relay, err := nostr.RelayConnect(ctx, url, nostr.RelayOptions{})
	if err != nil {
		return fmt.Errorf("connect failed: %w", err)
	}
	defer func() { _ = relay.Close() }()
	if err := relay.Publish(ctx, ev); err != nil {
		return fmt.Errorf("publish failed: %w", err)
	}
	return nil
}

// Fetch queries every relay and returns the events whose ID and signature
// check, plus the relay URLs that failed. A relay that fails midway keeps the
// verified events it sent and is still listed as failed: its result is
// partial, never full history. Intent cards are replaceable by (pubkey, d) (NIP-33),
// so only the newest card per address is kept (equal created_at: lower ID);
// other events are deduplicated by ID. A positive filter.Limit asks each relay
// for one page; a zero Limit walks each relay's whole history
// (relayquery.Walk). timeout bounds each relay.
func Fetch(ctx context.Context, relays []string, filter nostr.Filter, timeout time.Duration) ([]nostr.Event, []string) {
	var all []nostr.Event
	var failed []string
	for _, url := range relays {
		var got []nostr.Event
		var err error
		if filter.Limit > 0 {
			var page relayquery.Page
			page, err = relayquery.FetchWithTimeout(ctx, url, filter, timeout)
			got = page.Events
		} else {
			wctx, cancel := context.WithTimeout(ctx, timeout)
			_, err = relayquery.Walk(wctx, url, filter, func(ev nostr.Event) error { got = append(got, ev); return nil })
			cancel()
		}
		if err != nil {
			failed = append(failed, url)
		}
		all = append(all, got...)
	}
	return latest(filter, all), failed
}

// latest keeps the events whose ID and signature check. Events at a card
// address (kind, pubkey, d=hyphae-intent:…) are replaceable (NIP-33): only the
// newest (equal created_at: lower ID) counts, and it is kept only if it is
// still an intent card, so a stale copy never stands in for its replacement.
// Other events are deduplicated by ID. Finally, what does not match filter is
// dropped (a relay can send anything).
func latest(filter nostr.Filter, events []nostr.Event) []nostr.Event {
	var won []nostr.Event
	at := map[string]int{}
	for _, ev := range events {
		if !ev.CheckID() || !ev.VerifySignature() {
			continue
		}
		// A message's d is unique to it; collapsing messages by d would let a
		// later one with the same d hide one the other side already applied.
		addr := ev.ID.Hex()
		if d := ev.Tags.Find("d"); d != nil && strings.HasPrefix(d[1], wireevent.IntentDPrefix) {
			addr = fmt.Sprint(ev.Kind, ":", ev.PubKey.Hex(), ":", d[1])
		}
		i, ok := at[addr]
		switch {
		case !ok:
			at[addr] = len(won)
			won = append(won, ev)
		case ev.CreatedAt > won[i].CreatedAt || ev.CreatedAt == won[i].CreatedAt && ev.ID.Hex() < won[i].ID.Hex():
			won[i] = ev
		}
	}
	var out []nostr.Event
	for _, ev := range won {
		d := ev.Tags.Find("d")
		class, err := wireevent.Classify30078(ev.Tags)
		isCardAddr := d != nil && strings.HasPrefix(d[1], wireevent.IntentDPrefix)
		if filter.Matches(ev) && (!isCardAddr || ev.Kind == wireevent.Kind30078 && err == nil && class == wireevent.ClassIntentCard) {
			out = append(out, ev)
		}
	}
	return out
}

func signedIntent(ev *nostr.Event, want wireevent.Class) error {
	if ev == nil || ev.Kind != wireevent.Kind30078 || !ev.CheckID() || !ev.VerifySignature() {
		return errors.New("intent wire: not a signed kind 30078 event")
	}
	class, err := wireevent.Classify30078(ev.Tags)
	if err != nil {
		return err
	}
	if class != want {
		return errors.New("intent wire: unexpected kind 30078 class")
	}
	// A relay would delete a session message at its expiration (NIP-40) and
	// leave the two sides with different logs.
	if want == wireevent.ClassIntentMsg && ev.Tags.Find("expiration") != nil {
		return errors.New("intent wire: intent message must not expire")
	}
	return nil
}

func envelopeOf(ev *nostr.Event, plain string) (social.Envelope, error) {
	if len(plain) > social.MaxContentBytes {
		return social.Envelope{}, fmt.Errorf("intent wire: plaintext is %d bytes", len(plain))
	}
	return social.Envelope{
		ID: ev.ID.Hex(), Author: ev.PubKey.Hex(), CreatedAt: int64(ev.CreatedAt),
		Content: []byte(plain),
	}, nil
}

func hexChars(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
