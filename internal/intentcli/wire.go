// Package intentcli is the intent-protocol v2 wire format and local store.
package intentcli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/relayquery"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
)

const publishTimeout = 5 * time.Second

// BuildCard signs a public intent card. Content is the plaintext body.
// Tags are c, v, d, t=<category> and expiration=<expiresAt> (NIP-40).
func BuildCard(sk, iid string, body []byte, category string, expiresAt int64, now nostr.Timestamp) (*nostr.Event, error) {
	key, err := common.ParseSecretKey(sk)
	if err != nil {
		return nil, err
	}
	if !hexChars(iid, 32) {
		return nil, errors.New("intent wire: iid must be 32 lowercase hex characters")
	}
	if category == "" || expiresAt <= 0 {
		return nil, errors.New("intent wire: card needs a category and a positive expiration")
	}
	if len(body) > social.MaxContentBytes {
		return nil, fmt.Errorf("intent wire: card body is %d bytes", len(body))
	}
	ev := &nostr.Event{
		Kind: wireevent.Kind30078, CreatedAt: now, PubKey: key.Public(), Content: string(body),
		Tags: nostr.Tags{
			{"c", wireevent.IntentCategory},
			{"v", wireevent.IntentVersion},
			{"d", wireevent.IntentDPrefix + iid},
			{"t", category},
			{"expiration", fmt.Sprintf("%d", expiresAt)},
		},
	}
	if err := ev.Sign(key); err != nil {
		return nil, fmt.Errorf("intent wire: sign: %w", err)
	}
	return ev, nil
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
func OpenCard(ev *nostr.Event) (social.Envelope, error) {
	if err := signedIntent(ev, wireevent.ClassIntentCard); err != nil {
		return social.Envelope{}, err
	}
	return envelopeOf(ev, ev.Content)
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
	p := ev.Tags.Find("p")
	if p == nil || !strings.EqualFold(p[1], key.Public().Hex()) {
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

// Fetch queries every relay and returns events deduplicated by ID, plus the
// relay URLs that failed. A timeout of the caller's choosing bounds each relay.
func Fetch(ctx context.Context, relays []string, filter nostr.Filter, timeout time.Duration) ([]nostr.Event, []string) {
	var out []nostr.Event
	var failed []string
	seen := map[nostr.ID]bool{}
	for _, url := range relays {
		page, err := relayquery.FetchWithTimeout(ctx, url, filter, timeout)
		if err != nil {
			failed = append(failed, url)
			continue
		}
		for _, ev := range page.Events {
			if seen[ev.ID] {
				continue
			}
			seen[ev.ID] = true
			out = append(out, ev)
		}
	}
	return out, failed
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
