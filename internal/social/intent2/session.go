package intent2

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/iDoris-ai/hyphae/internal/social"
)

// State is a session's position in the handshake (01 §3.3).
// Confirmed, Declined, Withdrawn and Expired are terminal.
type State int

const (
	Open State = iota
	Responded
	Disclosing
	Proposing
	Matched
	Confirmed
	Declined
	Withdrawn
	Expired
)

func (s State) Terminal() bool { return s >= Confirmed } // terminal from Confirmed on

const (
	MaxMessages  = 16 // applied messages per side, intent not counted (01 §3.5)
	MaxProposals = 3  // proposals per side (01 §3.3 rule 4)
	matchedTTL   = 48 * 60 * 60
)

// Errors returned by Apply.
var (
	ErrTerminal    = errors.New("intent2: session is in a terminal state")
	ErrExpired     = errors.New("intent2: message is after expires_at")
	ErrNotParty    = errors.New("intent2: author is not a party to this session")
	ErrWrongIntent = errors.New("intent2: message does not reference this intent")
	ErrTooEarly    = errors.New("intent2: message is dated in the future")
	// ErrRejected means "not yet": the message may apply once missing ones
	// arrive, so offer it again. Only these wait: anything before respond
	// (Open), a disclose whose round is ahead (own round skipped, or the peer
	// behind), a propose whose base is not yet known or the crossing base
	// terms are missing, A's counter of its own current proposal (B's counter
	// of the same base would turn it into a crossing A wins), an accept of an
	// unknown proposal, a confirm before Matched, a reveal before Confirmed.
	// (A propose on an older chain link is "not yet" too, though in practice
	// it never applies.)
	ErrRejected = errors.New("intent2: message not allowed now")
	// ErrVoid is final: never offer the message again; the session does not
	// change. Void: a crossing loser (01 §3.3 rule 1); an accept of a void or
	// superseded proposal, or signed after valid_until (rule 10); a message
	// over the cap (§3.5); a second respond, or one from A; a disclose of a
	// round already used; a respond or disclose with a field or ask key the
	// dictionary refuses; a propose in Matched, while the proposer's accept
	// of the current proposal stands (rule 4), by B twice in a row, over the
	// cap, with terms the dictionary refuses, or with full terms once the
	// chain moved past its opening proposal; a second accept of the
	// current proposal; a confirm in Matched of another proposal, a second
	// one, or signed after the Matched deadline (rule 9); a second reveal; a
	// decline or withdraw by a side that confirmed; a withdraw by B.
	//
	// Messages an honest sender sends (it applies each of its own messages
	// locally before sending) get the same verdict on every replica whatever
	// the arrival order. A buggy or dishonest sender can make the verdict
	// depend on arrival order; arrival order, not a canonical order, decides
	// these until the fold of 28/35:
	//   - Two messages one side sent without seeing each other: duplicate
	//     respond, disclose of the same round, accept, confirm or reveal, or
	//     two proposals by one side on the same base. The first to arrive
	//     applies and the other is void, so replicas can keep different ones.
	//   - The cap counts messages in the order they applied, so which one
	//     ends up over 16 depends on arrival order. Honest play stays near 11
	//     per side and never reaches it.
	//   - Rule 4: a side's counter of P is void if that side's own accept of
	//     P arrived first, and applies (voiding the accept) otherwise.
	//   - Same state, different error: a proposal that can never apply may be
	//     ErrVoid on one replica and stay ErrRejected on another (B's second
	//     counter of A's P is a losing crossing right after B's first counter
	//     Y, but a propose on an older link once A countered Y; likewise B's
	//     counter Z of Y when A's same-side counter X of P is still waiting,
	//     versus after X won the crossing). Neither replica applies it.
	// ErrExpired is outside this: it depends on the local clock.
	ErrVoid = errors.New("intent2: message is void")
)

type Key struct{ Intent, Responder string } // intent event ID + responder pubkey

// Session is the handshake between intent author A (side 0) and one responder
// B (side 1), fed in delivery order. Routing A's private messages to the right
// session is the caller's job: an envelope does not name its recipient.
type Session struct {
	key           Key
	author        string
	expires       int64 // intent expires_at
	state         State
	round         [2]int // highest round each side sent (B's respond counts as 0)
	accepted      [2]bool
	acceptID      [2]string // event ID of each side's standing accept
	acceptAt      [2]int64  // signed created_at of each side's standing accept
	confirmed     [2]bool
	propID        string // current proposal event ID, "" before the first one
	propTerms     map[string]any
	propBy        int            // side that made the current proposal, -1 before the first
	propBase      string         // its predecessor: the base event ID, "" for a first proposal
	propBaseTerms map[string]any // resolved terms of that predecessor
	propUntil     int64          // current proposal's valid_until (accept deadline by signed time), 0 if none
	propCount     [2]int
	matchedAt     int64 // the later signed created_at of the two matching accepts
	matchedProp   string
	view          [2]map[string]any // disclosed fields per side; A starts with the offer
	changed       [2]map[string]bool
	revealed      [2]map[string]any
	counts        [2]int
	applied       map[string]bool
	void          map[string]bool // final rejections: crossing losers and superseded accepts
	props         map[string]bool // every proposal ever current
	sc            *Scenario       // the card's dictionary; nil for an unknown category/pv
	card          map[string]any  // the card's offer as published
}

// NewSession starts an Open session for a parsed intent and a responder.
// The intent author cannot respond to their own intent; a future-dated
// intent is rejected with ErrTooEarly (nothing is stored; offer it again later).
func NewSession(intent Message, responder string, now int64) (*Session, error) {
	b, ok := intent.Body.(*Intent)
	e := intent.Envelope
	switch {
	case !ok || !social.ValidHex32(responder):
		return nil, errors.New("intent2: session needs an intent message and a hex responder key")
	case e.CreatedAt > now+social.MaxClockSkew:
		return nil, ErrTooEarly
	case responder == e.Author:
		return nil, fmt.Errorf("%w: author cannot respond to their own intent", ErrNotParty)
	}
	sc, _ := Lookup(b.Category, b.PV) // nil: an unknown scenario, values unchecked
	offer := cloneFields(b.Offer)
	if offer == nil {
		offer = map[string]any{}
	}
	return &Session{
		key: Key{e.ID, responder}, author: e.Author, expires: b.ExpiresAt,
		sc: sc, card: cloneFields(offer),
		propBy: -1, applied: map[string]bool{e.ID: true}, void: map[string]bool{}, props: map[string]bool{},
		view:    [2]map[string]any{offer, {}},
		changed: [2]map[string]bool{{}, {}},
	}, nil
}

func (s *Session) Key() Key     { return s.key }
func (s *Session) State() State { return s.state }

// StateAt is State, but reports Expired once the trusted clock now is past
// Deadline. A proposal's valid_until never expires the session (01 §3.3 rule 10).
func (s *Session) StateAt(now int64) State {
	if !s.state.Terminal() && s.clockExpired(now) {
		return Expired
	}
	return s.state
}

// clockExpired: only the trusted local clock can expire a session.
func (s *Session) clockExpired(now int64) bool { return now > s.Deadline() }

// Deadline is the effective deadline: expires_at, or while Matched the earlier
// of it and matchedAt+48h (01 §3.3 rule 9). matchedAt is the later signed
// created_at of the two matching accepts, which both replicas hold, so both
// share one deadline; the local clock only decides whether it has passed.
func (s *Session) Deadline() int64 {
	if s.state == Matched {
		return min(s.expires, s.matchedAt+matchedTTL)
	}
	return s.expires
}

// CardOffer returns a copy of the offer of the card the session was created
// from, as published (A's View also holds A's later disclosures).
func (s *Session) CardOffer() map[string]any { return cloneFields(s.card) }

// MatchedProposal returns the proposal ID that produced Matched ("" if none).
func (s *Session) MatchedProposal() string { return s.matchedProp }

// View returns the fields side disclosed via respond/disclose (A's starts with
// the intent's offer). The caller gets a copy.
func (s *Session) View(side int) map[string]any {
	if side < 0 || side > 1 {
		return nil
	}
	return cloneFields(s.view[side])
}

// Changed returns the sorted keys whose disclosed value changed (changed_claim).
func (s *Session) Changed(side int) []string {
	if side < 0 || side > 1 {
		return nil
	}
	return slices.Sorted(maps.Keys(s.changed[side]))
}

// Revealed returns the fields side revealed after Confirmed.
func (s *Session) Revealed(side int) map[string]any {
	if side < 0 || side > 1 {
		return nil
	}
	return cloneFields(s.revealed[side])
}

// Confirmed reports whether side confirmed the match; Counts returns how many
// protocol messages side applied (not the intent).
func (s *Session) Confirmed(side int) bool { return side >= 0 && side <= 1 && s.confirmed[side] }
func (s *Session) Counts(side int) int {
	if side < 0 || side > 1 {
		return 0
	}
	return s.counts[side]
}

// Apply advances the session with m. now is the trusted local time of this
// call: only now can expire a session, and only once it is past Deadline.
// Redelivering an applied event ID is a no-op and a void one returns ErrVoid;
// nothing else is remembered, so out-of-order ErrRejected/ErrTooEarly messages
// should be offered again.
func (s *Session) Apply(m Message, now int64) error {
	e := m.Envelope
	if s.applied[e.ID] {
		return nil
	}
	if s.void[e.ID] {
		return ErrVoid
	}
	// Confirmed is terminal, but each side may still send its one reveal there,
	// and a buffered disclose sent before its sender's confirm still applies.
	lateOK := false
	switch m.Body.(type) {
	case *Reveal, *Disclose:
		lateOK = s.state == Confirmed
	}
	if s.state.Terminal() && !lateOK {
		return ErrTerminal
	}
	// Expiry applies only before Confirmed (01 §3.3 rules 8, 9): a reveal has
	// no deadline, or one side's contact could be kept and the other's dropped.
	// While Matched the clock does not move the state: a confirm signed by the
	// shared deadline still applies however late it arrives, as on the other
	// replica (rule 9); one signed after it is void below. So do a disclose
	// (rule 5) and a reveal ("not yet" until Confirmed), or one replica could
	// drop what the other keeps. StateAt reports Expired meanwhile; every
	// other message is refused.
	if s.state != Confirmed && s.clockExpired(now) {
		if s.state != Matched {
			s.state = Expired
			return ErrExpired
		}
		switch m.Body.(type) {
		case *Confirm, *Disclose, *Reveal:
		default:
			return ErrExpired
		}
	}
	if m.Ref != s.key.Intent {
		return ErrWrongIntent
	}
	side := 0
	if e.Author == s.key.Responder {
		side = 1
	} else if e.Author != s.author {
		return ErrNotParty
	}
	if e.CreatedAt > now+social.MaxClockSkew {
		return ErrTooEarly
	}
	// Exactly expires_at is still valid; a later sender timestamp rejects only it.
	if s.state != Confirmed && e.CreatedAt > s.expires {
		return ErrExpired
	}
	// Everything counts toward the per-side cap (accept included), except the
	// closing messages decline, withdraw and reveal: a side that used its 16
	// must still be able to stop, or hand over contact after Confirmed (01 §3.5).
	if !closing(m.Body) && s.counts[side] >= MaxMessages {
		s.void[e.ID] = true
		return fmt.Errorf("%w: %s from side %d over the message cap", ErrVoid, m.Type, side)
	}
	engaged := s.state == Responded || s.state == Disclosing || s.state == Proposing
	var ok, never bool // never: void (see ErrVoid), otherwise "not yet"
	switch b := m.Body.(type) {
	case *Respond: // only B, only once, only in Open, which never comes back
		ok = side == 1 && s.state == Open && s.fieldsOK(b.Fields) && s.askOK(b.Ask)
		never = !ok
		if ok {
			s.state = Responded // B's round 0
			s.merge(1, b.Fields)
		}
	case *Disclose:
		// Round n+1 needs both sides at round n. Not frozen by an accept, and
		// still applied in Matched and Confirmed: a disclose crossing the other
		// side's accept, or replayed late, must apply in every order.
		never = b.Round <= s.round[side] || !s.fieldsOK(b.Fields) || !s.askOK(b.Ask)
		if !never && (engaged || s.state == Matched || s.state == Confirmed) && b.Round <= MaxRound &&
			b.Round == s.round[side]+1 && s.round[1-side] >= s.round[side] {
			ok = true
			s.round[side] = b.Round
			if s.state == Responded { // never back from Proposing: order must not matter
				s.state = Disclosing
			}
			s.merge(side, b.Fields)
		}
	case *Propose:
		ok = s.applyPropose(side, e.ID, b)
	case *Accept: // must reference the current proposal, or none if there never was one
		switch {
		case s.void[b.Proposal], s.props[b.Proposal] && b.Proposal != s.propID,
			b.Proposal == "" && s.propID != "",
			b.Proposal != "" && b.Proposal == s.propID && s.lapsedAt(e.CreatedAt):
			// Final on every replica: it accepts a void or superseded proposal
			// (or the card once a proposal exists), or was signed after the
			// proposal's valid_until (rule 10). Had it arrived earlier, the
			// newer proposal would have voided it the same way.
			s.void[e.ID] = true
		case engaged && !s.accepted[side] &&
			(s.propID != "" && b.Proposal == s.propID || s.propID == "" && b.Proposal == ""):
			ok = true
			s.accepted[side], s.acceptID[side], s.acceptAt[side] = true, e.ID, e.CreatedAt
			if s.accepted[1-side] {
				// Signed times, not the local clock: both replicas hold both
				// accepts, so both start the 48h window at the same moment.
				s.state, s.matchedAt, s.matchedProp = Matched, max(s.acceptAt[0], s.acceptAt[1]), s.propID
			}
		default: // a second accept of the current proposal: a newer proposal would void it anyway
			never = s.accepted[side] && b.Proposal == s.propID
		}
	case *Confirm: // only in Matched, bound to the matched proposal, once per side
		if s.state == Matched {
			// Signed after the shared deadline: void on both replicas alike.
			never = s.confirmed[side] || b.Proposal != s.matchedProp || e.CreatedAt > s.matchedAt+matchedTTL
			if ok = !never; ok {
				s.confirmed[side] = true
				if s.confirmed[1-side] {
					s.state = Confirmed
				}
			}
		}
	case *Reveal: // only in Confirmed, once per side; state does not change
		if s.state == Confirmed {
			never = s.revealed[side] != nil
			if ok = !never; ok {
				s.revealed[side] = cloneFields(b.Fields)
			}
		}
	case *Decline: // either side, from any engaged state or Matched, unless it confirmed
		// A side that confirmed cannot take it back: the other side's confirm
		// may already be on its way, and Confirmed must not depend on order.
		never = s.confirmed[side]
		if !never && (engaged || s.state == Matched) {
			ok = true
			s.state = Declined
		}
	case *Withdraw: // only the intent author, any non-terminal state, unless A confirmed
		never = side != 0 || s.confirmed[0]
		if ok = !never; ok {
			s.state = Withdrawn
		}
	}
	if never {
		s.void[e.ID] = true
	}
	if !ok && s.void[e.ID] {
		return ErrVoid
	}
	if !ok {
		return fmt.Errorf("%w: %s from side %d in state %d", ErrRejected, m.Type, side, s.state)
	}
	s.applied[e.ID] = true
	s.counts[side]++
	return nil
}

// fieldsOK: every disclosed key is in the card's dictionary, neither sensitive
// nor reveal-only, with a value that passes CheckValue (vacuous for an unknown
// scenario). It depends only on the message and the card.
func (s *Session) fieldsOK(fields map[string]any) bool {
	return s.allOK(fields, func(k string, sp FieldSpec, v any) bool {
		return !sp.Sensitive && !sp.RevealOnly && s.sc.CheckValue(k, v) == nil
	})
}

// askOK: every ask key passes CheckAsk (vacuous for an unknown scenario).
func (s *Session) askOK(keys []string) bool { return s.sc == nil || s.sc.CheckAsk(keys) == nil }

// termsOK: every term key is term-usable in the dictionary, with a valid term
// value (checkTermValue: a meal budget cap, a single trade method).
func (s *Session) termsOK(terms map[string]any) bool {
	return s.allOK(terms, func(k string, sp FieldSpec, v any) bool {
		nv, err := NormValue(v)
		return sp.Terms && err == nil && checkTermValue(s.sc, sp, k, nv) == nil
	})
}

func (s *Session) allOK(m map[string]any, ok func(string, FieldSpec, any) bool) bool {
	if s.sc == nil {
		return true
	}
	for k, v := range m {
		if sp, known := s.sc.Fields[k]; !known || !ok(k, sp, v) {
			return false
		}
	}
	return true
}

// merge folds disclosed fields into side's view, remembering changed keys.
func (s *Session) merge(side int, fields map[string]any) {
	for k, val := range fields {
		if old, ok := s.view[side][k]; ok && !EqualValue(old, val) {
			s.changed[side][k] = true
		}
		s.view[side][k] = cloneValue(val)
	}
}

func closing(b any) bool {
	switch b.(type) {
	case *Decline, *Withdraw, *Reveal:
		return true
	}
	return false
}

// cloneFields deep-copies a field map (list values are slices); nil stays nil.
func cloneFields(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = cloneValue(v)
	}
	return out
}

func cloneValue(v any) any {
	switch x := v.(type) {
	case []string:
		return slices.Clone(x)
	case []int64:
		return slices.Clone(x)
	}
	return v
}
