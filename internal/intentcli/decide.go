package intentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

// peerInfo is the trial-version peer summary (03): the relation and the first
// contact the relation store holds (0: none). The trial has no invite chain,
// score, age attestation or meeting record: chain stays unknown (nil), and
// Adult and MetBefore stay false.
func peerInfo(meHex string, f SessionFile) intent2.PeerInfo {
	p, err := peerRelation(meHex, f.Peer)
	rel := "stranger"
	if err == nil && p.Relation.State == contact.Friend {
		rel = "friend"
	}
	return intent2.PeerInfo{Key: f.Peer, Relation: rel, FirstSeenAt: p.FirstContactAt}
}

// peerRelation is the stored relation row to peer (zero: no row, a stranger).
// peerState reads only its state.
func peerRelation(meHex, peerHex string) (storage.PeerRelation, error) {
	mePK, err := common.ParsePublicKey(meHex)
	if err != nil {
		return storage.PeerRelation{}, err
	}
	peerPK, err := common.ParsePublicKey(peerHex)
	if err != nil {
		return storage.PeerRelation{}, err
	}
	db, err := storage.OpenDB()
	if err != nil {
		return storage.PeerRelation{}, err
	}
	defer func() { _ = db.Close() }()
	return storage.NewRelationStore(db).Get(common.EncodeNpub(mePK), common.EncodeNpub(peerPK))
}

func warningsFor(rec *intent2.Record, f SessionFile, sess *intent2.Session, terms map[string]any) []intent2.Warning {
	return intent2.Warnings(intent2.WarnInput{Scenario: scenarioOf(rec), Record: rec, Role: rec.Role,
		Session: sess, MySide: f.Side, Peer: peerInfo(rec.Principal.Key, f), Terms: terms, Now: nowFn(), Loc: time.Local, PeerText: peerText(f)})
}

// peerText is the peer's text per event (their card and their logged
// messages), so the link_in_text rule sees links anywhere they wrote.
func peerText(f SessionFile) map[string]string {
	out := map[string]string{}
	entries := f.Log
	if f.Side == 1 {
		entries = append([]LogEntry{{Event: f.Intent}}, entries...)
	}
	for _, ent := range entries {
		var ev nostr.Event
		if json.Unmarshal(ent.Event, &ev) != nil || ev.PubKey.Hex() != f.Peer {
			continue
		}
		plain := ent.Plain
		if plain == nil {
			plain = json.RawMessage(ev.Content) // a card's content is its plaintext
		}
		var body any
		if json.Unmarshal(plain, &body) == nil {
			var sb strings.Builder
			collectText(body, &sb)
			out[ev.ID.Hex()] = sb.String()
		}
	}
	return out
}

func collectText(v any, sb *strings.Builder) {
	switch x := v.(type) {
	case string:
		sb.WriteString(x + " ")
	case []any:
		for _, it := range x {
			collectText(it, sb)
		}
	case map[string]any:
		for _, it := range x {
			collectText(it, sb)
		}
	}
}

func hasDangerOrBlock(ws []intent2.Warning) bool {
	for _, w := range ws {
		if w.Sev == "danger" || w.Sev == "block" {
			return true
		}
	}
	return false
}

// matchMap renders a MatchResult with stable JSON field names.
func matchMap(m intent2.MatchResult) map[string]any {
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return map[string]any{"fail": orEmpty(m.Fail), "unknown": orEmpty(m.Unknown), "ask": orEmpty(m.Ask),
		"unknown_sensitive": orEmpty(m.UnknownSensitive), "undecided": orEmpty(m.Undecided), "score": m.Score}
}

func matchOf(rec *intent2.Record, f SessionFile, sess *intent2.Session, meHex string) intent2.MatchResult {
	return intent2.Match(rec, scenarioOf(rec), sess.View(1-f.Side), myRound(f, meHex) < intent2.MaxRound)
}

// buildFC builds the final confirmation for a session's matched proposal.
func buildFC(rec *intent2.Record, f SessionFile, sess *intent2.Session, intentID, proposalID string, terms map[string]any) intent2.FinalConfirmation {
	return intent2.BuildConfirmation(confirmInput(rec, f, sess, intentID, proposalID, terms))
}

// confirmInput is what a final confirmation is built from; CheckAnswer
// rebuilds it from the current session to see whether anything moved.
func confirmInput(rec *intent2.Record, f SessionFile, sess *intent2.Session, intentID, proposalID string, terms map[string]any) intent2.ConfirmInput {
	return intent2.ConfirmInput{Scenario: scenarioOf(rec), Record: rec,
		Session: sess, MySide: f.Side, Peer: peerInfo(rec.Principal.Key, f), PeerText: peerText(f),
		IntentID: intentID, ProposalID: proposalID, Terms: terms, Now: nowFn(), Loc: time.Local}
}

// confirmedRevealFields are the record's reveal=confirmed fields that may go
// out after both sides confirmed: reveal-only keys of the dictionary that pass
// CheckOutgoing, the same set the final confirmation lists (inferred never
// leaves the device; a stored record may still hold another key at confirmed).
func confirmedRevealFields(rec *intent2.Record) map[string]any {
	out := map[string]any{}
	for k, fd := range rec.Offer {
		if fd.Tier == "match_only" && fd.Reveal == "confirmed" && fd.Src != "inferred" &&
			rec.CheckOutgoing("confirmed", map[string]any{k: fd.Val}) == nil {
			out[k] = fd.Val
		}
	}
	return out
}

// maybeReveal sends my one reveal if the session is Confirmed, I have
// reveal=confirmed fields and the log holds no reveal of mine yet; once send
// has logged it, revealed_sent is set too.
func (e *env) maybeReveal(ctx context.Context, key intent2.Key, f *SessionFile, sess *intent2.Session, rec *intent2.Record) (string, []string, error) {
	if f.RevealedSent || sess.Revealed(f.Side) != nil || sess.StateAt(nowFn()) != intent2.Confirmed {
		return "", nil, nil
	}
	fields := confirmedRevealFields(rec)
	if len(fields) == 0 {
		return "", nil, nil
	}
	if err := rec.CheckOutgoing("confirmed", fields); err != nil {
		return "", nil, err
	}
	// My Confirmed may rest on my own confirm that no relay has yet: the peer
	// would get my reveal while its fold still waits for that confirm.
	if cur, err := LoadSession(e.sk, key); err != nil || hasPending(cur, sess.AppliedIDs()) {
		return "", nil, errors.Join(err, errors.New("my earlier messages are not on a relay yet; the reveal waits until `hyphae intent sync` has sent them"))
	}
	id, ok, err := e.send(ctx, key, sess, f.Peer, map[string]any{"v": 2, "type": "reveal", "intent": key.Intent, "fields": fields})
	if err == nil { // logged by send: record it (a crash here leaves the log as the truth)
		f.RevealedSent = true
		err = SaveSession(e.sk, *f)
	}
	return id, ok, err
}

// termsOf is what an accept or confirm is about: the current proposal's
// terms, or with no proposal the card's own negotiable offer (accepting the
// card itself), so limits and warnings still apply to it.
func termsOf(f SessionFile, sess *intent2.Session, sc *intent2.Scenario) map[string]any {
	if _, terms, _, ok := sess.CurrentProposal(); ok {
		return terms
	}
	out := map[string]any{}
	if _, env, err := openRawCard(f.Intent); err == nil {
		if msg, err := intent2.Parse(env); err == nil {
			for k, v := range msg.Body.(*intent2.Intent).Offer {
				if sp, ok := sc.Fields[k]; ok && sp.Terms {
					out[k] = termShape(sc, sp, k, v)
				}
			}
		}
	}
	return out
}

// termShape turns a card offer value into the term it stands for where a term
// is one value (02): a budget range is its upper bound, and a one-item trade
// method list is that method. A card listing several methods stays a list, so
// accepting it is refused until someone proposes one method.
func termShape(sc *intent2.Scenario, sp intent2.FieldSpec, k string, v any) any {
	if r, ok := v.([]int64); ok && sp.Type == intent2.TRange && len(r) == 2 {
		return r[1]
	}
	if m, ok := v.([]string); ok && sc.Category == "trade" && k == "method" && len(m) == 1 {
		return m[0]
	}
	return v
}

// preApproved: in a scenario whose accept is human-only (date: MaxAuto below
// accept), my accept went through the human gate on the final confirmation,
// and that one yes may also cover the confirm of the same match (01 §4.4, 02
// §4 rule 3), but only while consentHolds. The confirmation shown then expires
// with the session (intent expiry, or 48h after Matched), so a Matched session
// is still within it.
func preApproved(rec *intent2.Record, f SessionFile, sess *intent2.Session) bool {
	return scenarioOf(rec).MaxAuto != "accept" && sess.StateAt(nowFn()) == intent2.Matched && !sess.Confirmed(f.Side)
}

// autoConfirmBlock says why a pre-approved confirm may not go out ("" if it may).
func autoConfirmBlock(rec *intent2.Record, f SessionFile, sess *intent2.Session) string {
	switch {
	case len(f.Consent) == 0:
		return "no accept-time consent saved"
	case !consentHolds(rec, f, sess):
		return "what was shown at accept has changed"
	case hasDangerOrBlock(warningsFor(rec, f, sess, termsOf(f, sess, scenarioOf(rec)))):
		return "a danger or block warning"
	}
	return ""
}

// consentHolds: the snapshot saved at my gated accept equals the snapshot of
// the session now (01 §4.4: terms and reveals unchanged). The snapshot covers
// terms, reveals, given/got and danger/block codes only; a new caution or info
// warning alone does not void the consent.
func consentHolds(rec *intent2.Record, f SessionFile, sess *intent2.Session) bool {
	now := consentSnapshot(rec, f, sess, termsOf(f, sess, scenarioOf(rec)))
	return len(f.Consent) > 0 && bytes.Equal(f.Consent, now)
}

// consentSnapshot is what a gated accept of terms shows: the terms, the raw
// reveals, given/got and the danger and block codes, as canonical JSON. Given
// and got are the raw views, not the cleaned display, so a change only cleaning
// hides (an invisible character) still breaks the match.
func consentSnapshot(rec *intent2.Record, f SessionFile, sess *intent2.Session, terms map[string]any) json.RawMessage {
	if t, err := intent2.NormFields(terms); err == nil && t != nil {
		terms = t
	}
	given, got := sess.View(f.Side), sess.View(1-f.Side)
	card, _ := rec.Card() // given = my view minus my card offer, as shown
	for k := range card {
		delete(given, k)
	}
	danger := []string{}
	for _, w := range warningsFor(rec, f, sess, terms) {
		if w.Sev == "danger" || w.Sev == "block" {
			danger = append(danger, w.Code)
		}
	}
	sort.Strings(danger)
	b, _ := json.Marshal(map[string]any{"terms": terms, "reveals": confirmedRevealFields(rec),
		"given": given, "got": got, "danger": danger})
	return b
}

// reloadAfterGate re-reads the session after a human gate, since a sync may
// have logged messages meanwhile, and refuses if anything arrived (even a
// pending or void one: its text can raise a warning the person never saw) or
// what the person was shown moved: the current proposal or either view. Every
// append lands at the tail, also one that evicts at the log cap.
func reloadAfterGate(sk nostr.SecretKey, key intent2.Key, shown *intent2.Session, shownLog []LogEntry) (*intent2.Session, error) {
	f, s, err := loadSessionState(sk, key)
	if err != nil {
		return nil, err
	}
	id, _, _, _ := s.CurrentProposal()
	was, _, _, _ := shown.CurrentProposal()
	if len(f.Log) != len(shownLog) || len(f.Log) > 0 && !bytes.Equal(f.Log[len(f.Log)-1].Event, shownLog[len(f.Log)-1].Event) || id != was || !reflect.DeepEqual(s.View(0), shown.View(0)) || !reflect.DeepEqual(s.View(1), shown.View(1)) {
		return nil, userErr(errors.New("the session changed while waiting for the answer; nothing was sent, run the command again"))
	}
	return s, nil
}

// showFC renders a final confirmation for the human gate: action, terms,
// reveals, given/got, peer, warnings, effects and outside are all shown in
// full (01 §4.4: never foldable into one button).
func showFC(fc intent2.FinalConfirmation) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 最终确认 (final confirmation) ===")
		fmt.Fprintf(gateOut, "步骤 step: %s  intent: %s  proposal: %s  不可撤回 irreversible: %v  choices: %v\n",
			fc.Step, fc.Intent, orDash(fc.Proposal), fc.Irreversible, fc.Choices)
		fmt.Fprintf(gateOut, "将发生 action: %s\n", cleanText(fc.Action))
		fmt.Fprintf(gateOut, "条款 terms: %s\n", mustJSON(fc.Terms))
		fmt.Fprintf(gateOut, "将交给对方 reveals: %s\n", mustJSON(fc.Reveals))
		fmt.Fprintf(gateOut, "你已说过 given: %s\n", mustJSON(fc.Given))
		fmt.Fprintf(gateOut, "对方说过 got: %s\n", mustJSON(fc.Got))
		fmt.Fprintf(gateOut, "对方 peer: %s\n", mustJSON(fc.Peer))
		fmt.Fprintf(gateOut, "警示 warnings: %s\n", mustJSON(fc.Warnings))
		if len(fc.MustAck) > 0 {
			fmt.Fprintf(gateOut, "必须逐条确认 must_ack: %v\n", fc.MustAck)
		}
		fmt.Fprintf(gateOut, "本机副作用 effects: %s\n", mustJSON(fc.Effects))
		fmt.Fprintf(gateOut, "协议之外 outside: %s\n", mustJSON(fc.Outside))
		fmt.Fprintf(gateOut, "过期 expires_at: %d\n", fc.ExpiresAt)
	}
}
