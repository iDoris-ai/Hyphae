package intentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
)

func respondCmd() *cli.Command {
	return &cli.Command{
		Name:      "respond",
		Usage:     "EXPERIMENTAL: respond to an intent card with fields picked from your own record",
		ArgsUsage: "<intent event id>",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "file", Usage: "Your intent record JSON file", Required: true},
			&cli.StringSliceFlag{Name: "fields", Usage: "Record keys to disclose at r0, comma-separated", Required: true},
			&cli.StringSliceFlag{Name: "ask", Usage: "Keys to ask the peer for, comma-separated"},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			want := c.Args().First()
			if !social.ValidHex32(want) {
				return userErr(fmt.Errorf("want an intent event id, got %q", want))
			}
			secs := c.Int("timeout")
			if secs < 1 || secs > 120 {
				return userErr(fmt.Errorf("want --timeout 1..120, got %d", secs))
			}
			timeout := time.Duration(secs) * time.Second
			raw, err := readRecordFile(c.String("file"))
			if err != nil {
				return userErr(err)
			}
			// The store keeps records compacted; compare and save them the same way.
			if cb := new(bytes.Buffer); json.Compact(cb, raw) == nil {
				raw = cb.Bytes()
			}
			rec, err := intent2.ParseRecord(raw)
			if err != nil {
				return userErr(err)
			}
			if err := rec.Validate(nowFn()); err != nil {
				return userErr(fmt.Errorf("record does not validate: %w", err))
			}
			if pk, err := common.ParsePublicKey(rec.Principal.Key); err != nil || pk.Hex() != e.meHex {
				return userErr(fmt.Errorf("principal.key is not the --as identity"))
			}
			id, err := nostr.IDFromHex(want)
			if err != nil {
				return userErr(err)
			}
			filter := nostr.Filter{Kinds: []nostr.Kind{wireevent.Kind30078}, IDs: []nostr.ID{id}}
			events, failed := fetchFn(ctx, e.relays, filter, timeout)
			var card *nostr.Event
			var intent *intent2.Intent
			for i := range events {
				if events[i].ID.Hex() == want {
					card, intent = &events[i], liveCard(&events[i], rec.Category, nowFn())
					break
				}
			}
			switch {
			case card == nil && len(failed) > 0: // a relay that did not answer may hold it
				return netErr(fmt.Errorf("card %s not found and relays failed: %v", want, failed))
			case card == nil:
				return userErr(fmt.Errorf("no intent card with id %s", want))
			case intent == nil:
				return userErr(fmt.Errorf("card %s is not a live %s intent card", want, rec.Category))
			}
			author := card.PubKey.Hex()
			if author == e.meHex {
				return userErr(fmt.Errorf("cannot respond to my own intent"))
			}
			if intent.PV != rec.PV {
				return userErr(fmt.Errorf("card is %s pv %d, record is pv %d", intent.Category, intent.PV, rec.PV))
			}
			sc := scenarioOf(rec)
			if len(sc.Roles) > 0 {
				if intent.Role == nil || !slices.Contains(sc.Roles, *intent.Role) || *intent.Role == rec.Role {
					return userErr(fmt.Errorf("scenario %s needs the opposite role (card %v, record %q)",
						rec.Category, intent.Role, rec.Role))
				}
			}
			// My own gate (01: who may enter a session) holds before any session
			// exists or any field is sent.
			if rec.Mandate.Gate.FriendsOnly {
				if st, err := peerState(e.meHex, author); err != nil || st != contact.Friend {
					return userErr(errors.Join(err, errors.New("gate.friends_only: the card's author is not a friend")))
				}
			}
			fields, err := fieldsFromRecord(rec, c.StringSlice("fields"), "r0")
			if err != nil {
				return userErr(err)
			}
			ask := c.StringSlice("ask")
			if err := validAsk(sc, ask); err != nil {
				return userErr(err)
			}
			key := intent2.Key{Intent: want, Responder: e.meHex}
			// Only an unsent session (an earlier respond that never went out)
			// may be replaced; a session with messages keeps its log. An empty
			// log can still mean "published, then crashed": look on the relays.
			if old, err := LoadSession(e.sk, key); err == nil {
				if len(old.Log) == 0 {
					if err := e.recoverRespond(ctx, key, author, timeout); err != nil {
						return err
					}
				}
				if now, err := LoadSession(e.sk, key); err != nil || len(now.Log) > 0 {
					return userErr(fmt.Errorf("already responded: session %s", sessionName(key)))
				}
			}
			// A stored record is never replaced: not my published card's, and not
			// one whose reveals a person may already have approved.
			if old, err := LoadRecord(e.sk, rec.IID); err == nil {
				if len(old.Event) > 0 || !sameRecordJSON(old.Record, raw) {
					return userErr(fmt.Errorf("iid %s is already used by another record or my published intent; use a new iid", rec.IID))
				}
				raw = old.Record // same record, maybe other spacing: keep the stored bytes
			}
			// The responder has no card of its own: store the record as-is.
			if err := SaveRecordOnly(e.sk, raw, nowFn()); err != nil {
				return err
			}
			rawCard, err := json.Marshal(card)
			if err != nil {
				return err
			}
			f := SessionFile{Intent: rawCard, IntentObservedAt: nowFn(), Side: 1,
				Peer: author, Responder: e.meHex, IID: rec.IID}
			if err := CreateSession(e.sk, f, rec.Mandate.Peers); err != nil && !errors.Is(err, os.ErrExist) {
				return err
			}
			sf, sess, err := loadSessionState(e.sk, key)
			if err != nil {
				return err
			}
			if sf.IID != rec.IID { // an unsent session from another record
				return userErr(fmt.Errorf("session %s was opened with record %s; respond with that record", sessionName(key), sf.IID))
			}
			body := map[string]any{"v": 2, "type": "respond", "intent": want, "fields": fields, "via": "agent"}
			if len(ask) > 0 {
				body["ask"] = ask
			}
			mid, ok, err := e.send(ctx, key, sess, author, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": mid, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("responded to %s, session %s, message %s\n", want, sessionName(key), mid)
			})
			return nil
		},
	}
}

// maxRecordFile bounds a --file record read.
const maxRecordFile = 1 << 20

func readRecordFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxRecordFile+1))
	if err == nil && len(raw) > maxRecordFile {
		err = fmt.Errorf("%s is larger than %d bytes", path, maxRecordFile)
	}
	return raw, err
}

// recoverRespond looks on the relays for a respond of mine to this intent that
// was published but never logged, and logs it, so a retry does not sign a
// second, different respond (01 §3.4).
func (e *env) recoverRespond(ctx context.Context, key intent2.Key, author string, timeout time.Duration) error {
	filter := MessageFilter(author, 0, 0) // full history
	filter.Authors = []nostr.PubKey{nostr.MustPubKeyFromHex(e.meHex)}
	events, failed := fetchFn(ctx, e.relays, filter, timeout)
	var first *nostr.Event // the earliest one is what the peer applied
	var plain []byte
	for i := range events {
		opened, _, err := e.openAny(&events[i])
		if err != nil {
			continue
		}
		if msg, err := intent2.Parse(opened); err == nil && msg.Type == "respond" && msg.Ref == key.Intent &&
			(first == nil || events[i].CreatedAt < first.CreatedAt) {
			first, plain = &events[i], opened.Content
		}
	}
	if first != nil {
		return AppendEvent(e.sk, key, *first, plain, nowFn())
	}
	if len(failed) > 0 {
		return netErr(fmt.Errorf("cannot check for an earlier respond, relays failed: %v", failed))
	}
	return nil
}

// openAny opens an intent message addressed to me, or one I sent (NIP-44 is
// symmetric, so my key and the p-tag peer decrypt it). other is the peer.
func (e *env) openAny(ev *nostr.Event) (social.Envelope, string, error) {
	if ev.PubKey.Hex() != e.meHex {
		opened, err := OpenMessage(ev, e.skHex)
		return opened, ev.PubKey.Hex(), err
	}
	if err := signedIntent(ev, wireevent.ClassIntentMsg); err != nil {
		return social.Envelope{}, "", err
	}
	key, err := common.ParseSecretKey(e.skHex)
	if err != nil {
		return social.Envelope{}, "", err
	}
	p := ev.Tags.Find("p")
	if p == nil {
		return social.Envelope{}, "", errors.New("intent: message has no p tag")
	}
	peer, err := nostr.PubKeyFromHex(p[1])
	if err != nil {
		return social.Envelope{}, "", err
	}
	plain, err := crypto.DecryptMessage(ev.Content, key, peer)
	if err != nil {
		return social.Envelope{}, "", err
	}
	opened, err := envelopeOf(ev, plain)
	return opened, peer.Hex(), err
}
