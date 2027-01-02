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
	"strconv"
	"strings"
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
			// NIP-33: a newer card under the same author + d replaces this one;
			// publish never re-signs a card, so a newer one is a withdrawal
			// tombstone (01 §3.4). Best effort: the author refuses it too (route).
			byD := nostr.Filter{Kinds: []nostr.Kind{wireevent.Kind30078}, Authors: []nostr.PubKey{card.PubKey}, Tags: nostr.TagMap{"d": {card.Tags.GetD()}}}
			later, _ := fetchFn(ctx, e.relays, byD, timeout)
			for i := range later {
				if ev := &later[i]; ev.PubKey == card.PubKey && ev.Tags.GetD() == card.Tags.GetD() && newer(ev, card) && int64(ev.CreatedAt) <= nowFn()+social.MaxClockSkew {
					if _, err := OpenCard(ev); err == nil {
						return userErr(fmt.Errorf("card %s was replaced by a newer version from its author (withdrawn)", want))
					}
				}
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
			// Last check before anything is stored or sent (README decision 4).
			if err := e.reserveStrangerSession(key, author); err != nil {
				return err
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
			// via (01 §3.2): respond has no human gate, and a terminal is not a
			// person's yes, so it never claims "human".
			body := map[string]any{"v": 2, "type": "respond", "intent": want, "fields": fields, "via": "agent"}
			if len(ask) > 0 {
				body["ask"] = ask
			}
			mid, ok, err := e.send(ctx, key, sess, author, body)
			if err != nil {
				return err
			}
			// Only my side is known: the author may never open a session for it
			// (its peers limit, a block), yet it counts toward my mandate.peers until it ends.
			out := map[string]any{"session": sessionName(key), "message": mid, "relays_ok": ok, "author_confirmed": false}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("responded to %s, session %s, message %s (not yet confirmed by the author)\n", want, sessionName(key), mid)
			})
			return nil
		},
	}
}

func discloseCmd() *cli.Command {
	return &cli.Command{
		Name:      "disclose",
		Usage:     "EXPERIMENTAL: disclose fields at the next round (my last round + 1, <= 4)",
		ArgsUsage: "<session>",
		Flags: append(baseFlags(),
			&cli.StringSliceFlag{Name: "fields", Usage: "Record keys to disclose, comma-separated", Required: true},
			&cli.StringSliceFlag{Name: "ask", Usage: "Keys to ask the peer for, comma-separated"},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			key, f, err := sessionRef(e.sk, c.Args().First())
			if err != nil {
				return err
			}
			rec, err := recordOf(e.sk, f)
			if err != nil {
				return err
			}
			_, sess, err := loadSessionState(e.sk, key)
			if err != nil {
				return err
			}
			last := myRound(f, e.meHex)
			round := last + 1
			if round > intent2.MaxRound {
				return userErr(fmt.Errorf("rounds exhausted (my last round %d)", last))
			}
			fields, err := fieldsFromRecord(rec, c.StringSlice("fields"), "r"+strconv.Itoa(round))
			if err != nil {
				return userErr(err)
			}
			ask := c.StringSlice("ask")
			if err := validAsk(scenarioOf(rec), ask); err != nil {
				return userErr(err)
			}
			body := map[string]any{"v": 2, "type": "disclose", "intent": key.Intent, "round": round, "fields": fields}
			if len(ask) > 0 {
				body["ask"] = ask
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "round": round, "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("disclosed round %d in session %s, message %s\n", round, sessionName(key), id)
			})
			return nil
		},
	}
}

func declineCmd() *cli.Command {
	return &cli.Command{
		Name:      "decline",
		Usage:     "EXPERIMENTAL: decline a session with a code (and optional reason)",
		ArgsUsage: "<session>",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "code", Usage: "no_fit terms human safety busy timeout", Required: true},
			&cli.StringFlag{Name: "reason", Usage: "Free text (not allowed with no_fit)"},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			key, f, err := sessionRef(e.sk, c.Args().First())
			if err != nil {
				return err
			}
			_, sess, err := loadSessionState(e.sk, key)
			if err != nil {
				return err
			}
			body := map[string]any{"v": 2, "type": "decline", "intent": key.Intent, "code": c.String("code")}
			if r := c.String("reason"); r != "" && c.String("code") == "no_fit" {
				return userErr(fmt.Errorf("no_fit never carries a reason (01 §3.2)"))
			} else if r != "" {
				body["reason"] = r
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("declined session %s, message %s\n", sessionName(key), id)
			})
			return nil
		},
	}
}

func withdrawCmd() *cli.Command {
	return &cli.Command{
		Name:      "withdraw",
		Usage:     "EXPERIMENTAL: withdraw an intent; every live session of it gets the withdraw",
		ArgsUsage: "<intent event id>",
		Flags:     baseFlags(),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			want := c.Args().First()
			if _, err := LookupIID(e.sk, want); err != nil {
				return userErr(fmt.Errorf("not one of my intents: %w", err))
			}
			// A respond still on the relays (not synced yet) would open a live
			// session later that never got the withdraw: bring those in first.
			events, fetchFailed := fetchFn(ctx, e.relays, MessageFilter(e.meHex, 0, 0), 10*time.Second)
			for i := range events {
				if opened, other, err := e.openAny(&events[i]); err == nil {
					if msg, err := intent2.Parse(opened); err == nil && msg.Type == "respond" && msg.Ref == want {
						if key, err := e.route(msg, other, false); err == nil {
							_ = AppendEvent(e.sk, key, events[i], opened.Content, nowFn())
						}
					}
				}
			}
			sessions, err := ListSessions(e.sk)
			if err != nil {
				return err
			}
			sent, failed, code := []string{}, []string{}, common.ErrCodeNetwork
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil || id != want {
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				// A withdraw logged by an earlier run but on no relay yet: send it
				// now, or the session below looks over while the peer never heard.
				_, rerr := e.republish(ctx, key)
				f, sess, err := loadSessionState(e.sk, key)
				over := err == nil && sess.StateAt(nowFn()).Terminal() // one read: the state can expire between calls
				if over && hasPending(f, sess.AppliedIDs()) {
					err = errors.Join(rerr, netErr(errors.New("my closing message is logged but on no relay yet")))
				} else if over {
					continue // already over; a Confirmed deal stands and gets no withdraw, but the card still comes down
				}
				if err == nil && sess.Confirmed(f.Side) {
					err = userErr(errors.New("I confirmed: withdraw is no longer allowed (01 §3.3 rule 6)"))
				} else if err == nil {
					var mid string
					if mid, _, err = e.send(ctx, key, sess, f.Peer, map[string]any{"v": 2, "type": "withdraw", "intent": id}); err == nil {
						sent = append(sent, mid)
						continue
					}
				}
				failed = append(failed, sessionName(key)+": "+err.Error())
				if ee := (*common.ExitError)(nil); !errors.As(err, &ee) || ee.Code != common.ErrCodeNetwork {
					code = common.ErrCodeUser // a refusal, not a transient failure
					if ee != nil {
						code = ee.Code
					}
				}
			}
			card, cardOK := "", []string{}
			// Every session of it is over (or there was none, as far as a full
			// fetch shows): take the card down.
			if len(failed) == 0 && len(fetchFailed) == 0 {
				if card, cardOK, err = e.withdrawCard(ctx, want); err != nil {
					card, cardOK = "", []string{}
					failed = append(failed, "card: "+err.Error())
				}
			}
			if len(fetchFailed) > 0 {
				failed = append(failed, fmt.Sprintf("relays %v failed: unsynced responders may have been missed", fetchFailed))
			}
			out := map[string]any{"intent": want, "sessions": len(sent), "messages": sent, "failed": failed, "card_tombstone": card, "card_relays_ok": cardOK}
			if card != "" && len(cardOK) < len(e.relays) { // a relay that missed the tombstone still lists the card
				out["warning"] = fmt.Sprintf("card tombstone reached %d of %d relays; the others may still list the card", len(cardOK), len(e.relays))
			}
			if len(failed) > 0 { // the others were still sent
				return common.NewExitErrorWithData(code,
					fmt.Errorf("withdraw sent in %d session(s), failed in %d: %v", len(sent), len(failed), failed), out)
			}
			common.Emit(e.jsonMode, out, func() {
				if w, ok := out["warning"]; ok {
					fmt.Fprintf(os.Stderr, "warning: %s\n", w)
				}
				fmt.Printf("withdrew intent %s from %d session(s); card tombstone %s on %v\n", want, len(sent), orDash(card), cardOK)
			})
			return nil
		},
	}
}

// tombstoneTTL: a card that expires this soon after its created_at is a
// withdrawal tombstone (01 §3.4); publish refuses real cards that short.
const tombstoneTTL = 60

// withdrawCard republishes my card under the same d tag (NIP-33) as a
// tombstone (01 §3.4): the same body, dated after the old card, with
// expires_at tombstoneTTL later, which readers treat as withdrawn (the margin
// lets a slow publish still arrive unexpired). okRelays may be a subset.
func (e *env) withdrawCard(ctx context.Context, intentID string) (string, []string, error) {
	iid, err := LookupIID(e.sk, intentID)
	if err != nil {
		return "", nil, err
	}
	rf, err := LoadRecord(e.sk, iid)
	if err != nil {
		return "", nil, err
	}
	var old nostr.Event
	var body map[string]any
	if err := json.Unmarshal(rf.Event, &old); err != nil {
		return "", nil, err
	}
	dec := json.NewDecoder(strings.NewReader(old.Content))
	dec.UseNumber()
	if err := dec.Decode(&body); err != nil {
		return "", nil, err
	}
	at := max(nowFn(), int64(old.CreatedAt)+1)
	body["expires_at"] = at + tombstoneTTL
	raw, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	category, _ := body["category"].(string)
	ev, err := BuildCard(e.skHex, iid, raw, category, at+tombstoneTTL, nostr.Timestamp(at))
	if err != nil {
		return "", nil, err
	}
	// Marked before it goes out: from here on no new session opens for it
	// (route) and publish never re-sends the old card, even if this send fails.
	if err := MarkWithdrawn(e.sk, iid, nowFn()); err != nil {
		return "", nil, err
	}
	ok, err := publishFn(ctx, e.relays, *ev)
	if err != nil {
		return "", nil, netErr(fmt.Errorf("%w (withdrawn here already; run withdraw again to send the tombstone)", err))
	}
	return ev.ID.Hex(), ok, nil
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
	// signedIntent's ClassIntentMsg means exactly one well-formed p tag.
	peer, err := nostr.PubKeyFromHex(ev.Tags.Find("p")[1])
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
