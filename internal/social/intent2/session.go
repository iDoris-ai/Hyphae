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
	ErrRejected    = errors.New("intent2: message not allowed now") // may apply after other messages arrive
	ErrTooEarly    = errors.New("intent2: message is dated in the future")
	// ErrVoid means the message lost a crossing-proposal tie-break (01 §3.3
	// rule 1). It is final: never offer it again.
	ErrVoid = errors.New("intent2: proposal lost a crossing tie-break and is void")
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
	confirmed     [2]bool
	propID        string // current proposal event ID, "" before the first one
	propTerms     map[string]any
	propBy        int            // side that made the current proposal, -1 before the first
	propBase      string         // its predecessor: the base event ID, "" for a first proposal
	propBaseTerms map[string]any // resolved terms of that predecessor
	propUntil     int64          // current proposal's valid_until, 0 if none
	propCount     [2]int
	matchedAt     int64
	matchedProp   string
	view          [2]map[string]any // disclosed fields per side; A starts with the offer
	changed       [2]map[string]bool
	revealed      [2]map[string]any
	counts        [2]int
	applied       map[string]bool
	void          map[string]bool // proposals that lost a crossing tie-break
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
	offer := cloneFields(b.Offer)
	if offer == nil {
		offer = map[string]any{}
	}
	return &Session{
		key: Key{e.ID, responder}, author: e.Author, expires: b.ExpiresAt,
		propBy: -1, applied: map[string]bool{e.ID: true}, void: map[string]bool{},
		view:    [2]map[string]any{offer, {}},
		changed: [2]map[string]bool{{}, {}},
	}, nil
}

func (s *Session) Key() Key     { return s.key }
func (s *Session) State() State { return s.state }

// StateAt is State, but reports Expired once the trusted clock now is past the
// deadline (expires_at, or matchedAt+48h / the matched proposal's valid_until
// while Matched). A lapsed proposal valid_until never expires the session
// (01 §3.3 rule 10); it only voids the proposal, lazily in Apply.
func (s *Session) StateAt(now int64) State {
	if !s.state.Terminal() && s.clockExpired(now) {
		return Expired
	}
	return s.state
}

// clockExpired: only the trusted local clock can expire a session.
func (s *Session) clockExpired(now int64) bool {
	if now > s.expires {
		return true
	}
	if s.state == Matched {
		d := s.matchedAt + matchedTTL
		if s.propUntil > 0 && s.propUntil < d {
			d = s.propUntil
		}
		return now > d
	}
	return false
}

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

// Apply advances the session with m. now is the trusted local time at which
// the caller first observed m: only now can expire a session. When re-offering
// a buffered message, pass the time of this call, not its first observation, or
// the Matched deadline could start before the match. Redelivering an
// applied event ID is a no-op; nothing else is remembered, so out-of-order
// ErrRejected/ErrTooEarly messages should be offered again.
func (s *Session) Apply(m Message, now int64) error {
	e := m.Envelope
	if s.applied[e.ID] {
		return nil
	}
	if s.void[e.ID] {
		return ErrVoid
	}
	// Confirmed is terminal, but each side may still send its one reveal there.
	_, isReveal := m.Body.(*Reveal)
	if s.state.Terminal() && !(isReveal && s.state == Confirmed) {
		return ErrTerminal
	}
	// Expiry applies only before Confirmed (01 §3.3 rules 8, 9): a reveal has
	// no deadline, or one side's contact could be kept and the other's dropped.
	if s.state != Confirmed && s.clockExpired(now) {
		s.state = Expired
		return ErrExpired
	}
	s.voidLapsedProposal(now) // rule 10: a lapsed proposal voids, the session does not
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
		return fmt.Errorf("%w: %s from side %d over the message cap", ErrRejected, m.Type, side)
	}
	engaged := s.state == Responded || s.state == Disclosing || s.state == Proposing
	var ok bool
	switch b := m.Body.(type) {
	case *Respond: // only B, only once, only in Open
		if side == 1 && s.state == Open {
			ok = true
			s.state = Responded // B's round 0
			s.merge(1, b.Fields)
		}
	case *Disclose:
		// Round n+1 needs both sides at round n; frozen once the current
		// proposal has any accept (or either side accepted with no proposal).
		if engaged && !s.accepted[0] && !s.accepted[1] && b.Round <= MaxRound &&
			b.Round == s.round[side]+1 && s.round[1-side] >= s.round[side] {
			ok = true
			s.round[side], s.state = b.Round, Disclosing
			s.merge(side, b.Fields)
		}
	case *Propose:
		ok = s.applyPropose(side, e.ID, b)
	case *Accept: // must reference the current proposal, or none if there is none
		if engaged && !s.accepted[side] &&
			(s.propID != "" && b.Proposal == s.propID || s.propID == "" && b.Proposal == "") {
			ok = true
			s.accepted[side] = true
			if s.accepted[1-side] {
				s.state, s.matchedAt, s.matchedProp = Matched, now, s.propID
			}
		}
	case *Confirm: // only in Matched, bound to the matched proposal, once per side
		if s.state == Matched && !s.confirmed[side] &&
			(s.matchedProp != "" && b.Proposal == s.matchedProp || s.matchedProp == "" && b.Proposal == "") {
			ok = true
			s.confirmed[side] = true
			if s.confirmed[1-side] {
				s.state = Confirmed
			}
		}
	case *Reveal: // only in Confirmed, once per side; state does not change
		if s.state == Confirmed && s.revealed[side] == nil {
			ok = true
			s.revealed[side] = cloneFields(b.Fields)
		}
	case *Decline: // either side, from any engaged state or Matched
		if engaged || s.state == Matched {
			ok = true
			s.state = Declined
		}
	case *Withdraw: // only the intent author, any non-terminal state
		if side == 0 {
			ok = true
			s.state = Withdrawn
		}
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
