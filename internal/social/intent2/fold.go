package intent2

import (
	"cmp"
	"errors"
	"slices"

	"github.com/iDoris-ai/hyphae/internal/social"
)

// Fold builds the session from the intent and every message received for it
// (01 §3.3). Messages are taken in canonical order, signed created_at then
// event ID, and the earliest one that applies is applied next: a "not yet"
// message (ErrRejected) is retried after every success, any other refusal
// leaves it out of this fold. So the state is a function of the message set:
// two replicas holding the same messages agree whatever the arrival order,
// and every rule that compares two messages ("signed after the same side's
// confirm", "the first accept counts", "accept before own proposal") is
// decided by canonical order. now only leaves out messages dated past
// now+MaxClockSkew (a suffix of that order) and checks the intent itself;
// deadlines are judged by signed time, and the local clock only answers "can
// I still act" through StateAt.
//
// Reveal safety. The CLI sends a reveal only once its fold is Confirmed, so
// Confirmed must not be undone by a message that arrives later. What could
// undo it is a message canonically before a counted accept or confirm: a
// cancel, a proposal, or an earlier accept by the same side. An honest side
// sends its confirm only when its own fold, which holds all its earlier
// messages, is Matched on that proposal, and after an accept it sends no
// proposal of its own while the accept stands, and after a confirm no
// cancel or proposal at all. So with honest peers every message missing from a Confirmed
// fold is either one the sender already folded before confirming, or a late
// disclose or reveal, which apply in Confirmed without changing the state;
// TestFoldConfirmedIsMonotone checks this on every subset of realistic flows.
// A dishonest peer can still flip it after the fact by backdating, e.g. a
// decline signed before its own confirm or a second, earlier accept that moves
// the Matched deadline: both replicas then agree on the new state, and the
// peer gets nothing its own confirm did not already give it. The same flip
// would follow if a client confirmed without having folded its own earlier
// cancel: the argument above assumes a side's own messages are in its fold.
// The CLI keeps that true: it logs each message before publishing it, under
// the store lock and only if the stored fold still allows it
// (intentcli.AppendOwn), so neither a second local process nor a crash after
// publishing can leave one of my sent messages out of my own fold.
func Fold(intent Message, responder string, msgs []Message, now int64) (*Session, error) {
	s, err := NewSession(intent, responder, now)
	if err != nil {
		return nil, err
	}
	sorted := slices.Clone(msgs)
	slices.SortFunc(sorted, func(a, b Message) int { return canonOf(a.Envelope).cmp(canonOf(b.Envelope)) })
	// A cancel signed after its side's first confirm is void even while that
	// confirm still waits for Matched (clock skew, or a same-second tie)...
	var first [2]*canon
	for _, m := range sorted {
		side := slices.Index([]string{s.author, s.key.Responder}, m.Envelope.Author)
		if _, ok := m.Body.(*Confirm); ok && side >= 0 && m.Ref == s.key.Intent && first[side] == nil &&
			m.Envelope.CreatedAt <= min(now+social.MaxClockSkew, s.expires) {
			c := canonOf(m.Envelope)
			first[side] = &c
		}
	}
	foldOnce(s, first, sorted, now)
	// ...but only if that side's confirm counts in the end: one that never
	// applies (say a backdated proposal voided the accepts) must not keep
	// the side from cancelling. Fold again without it.
	again := false
	for k := range 2 {
		if first[k] != nil && !s.confirmed[k] {
			first[k], again = nil, true
		}
	}
	if again {
		s, _ = NewSession(intent, responder, now)
		foldOnce(s, first, sorted, now)
	}
	return s, nil
}

// foldOnce applies sorted to the fresh session s: always the canonically
// earliest message that applies next.
func foldOnce(s *Session, first [2]*canon, sorted []Message, now int64) {
	s.firstConfirm = first
	todo := slices.Clone(sorted)
	for i := 0; i < len(todo); {
		switch err := s.Apply(todo[i], now); {
		case err == nil: // restart: an earlier "not yet" message may apply now
			todo, i = slices.Delete(todo, i, i+1), 0
		case errors.Is(err, ErrRejected):
			i++
		default:
			todo = slices.Delete(todo, i, i+1)
		}
	}
}

// canon is a message's place in canonical order: signed time, then event ID.
type canon struct {
	at int64
	id string
}

func canonOf(e social.Envelope) canon { return canon{e.CreatedAt, e.ID} }

func (a canon) cmp(b canon) int { return cmp.Or(cmp.Compare(a.at, b.at), cmp.Compare(a.id, b.id)) }

// afterOwnConfirm: e is canonically after side's first confirm (see Fold).
func (s *Session) afterOwnConfirm(side int, e social.Envelope) bool {
	return s.firstConfirm[side] != nil && s.firstConfirm[side].cmp(canonOf(e)) < 0
}
