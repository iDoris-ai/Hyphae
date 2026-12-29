package intentcli

import (
	"encoding/json"
	"errors"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// Replay rebuilds the session. Entries apply in log order from each event's
// id, author, and created_at plus Plain. The clock is local and monotone: each
// entry runs at the latest observed_at seen so far, and a buffered entry that
// becomes applicable runs at the time of the entry that unblocked it, so a
// Matched deadline never starts before the match. A too-early entry is retried
// at the moment it stops being too early (created_at - MaxClockSkew), before
// any later entry and up to now, the caller's clock; so the result depends on
// now only through which too-early entries have come due. ErrRejected and
// ErrTooEarly stay pending and are retried after each later success until a
// pass makes no progress. ErrVoid and any other error are dropped.
func Replay(f SessionFile, now int64) (*intent2.Session, []LogEntry, error) {
	r, err := replay(f, now)
	if err != nil {
		return nil, nil, err
	}
	return r.s, r.pending, nil
}

type replayed struct {
	s       *intent2.Session
	pending []LogEntry
	fates   map[string]error // event ID -> nil if applied, else why it was dropped
}

func replay(f SessionFile, now int64) (replayed, error) {
	r := replayed{fates: map[string]error{}}
	_, env, err := openRawCard(f.Intent)
	if err != nil {
		return r, err
	}
	msg, err := intent2.Parse(env)
	if err != nil {
		return r, err
	}
	who, err := responderOf(f, env.Author)
	if err != nil {
		return r, err
	}
	if f.IntentObservedAt <= 0 {
		return r, errors.New("intent store: missing intent observed_at")
	}
	s, err := intent2.NewSession(msg, who, f.IntentObservedAt)
	r.s = s
	if err != nil {
		return r, err
	}
	var wait []replayItem
	clock := f.IntentObservedAt
	for _, ent := range f.Log {
		m, err := storedMessage(ent)
		if err != nil {
			continue
		}
		if ent.ObservedAt > clock {
			clock = ent.ObservedAt
			wait = drain(s, comeDue(s, wait, clock, r.fates), clock, r.fates)
		}
		err = s.Apply(m, clock)
		switch fate(err) {
		case fateOK:
			r.fates[m.Envelope.ID] = nil
			wait = drain(s, wait, clock, r.fates)
		case fateRetry:
			wait = append(wait, replayItem{ent, m, err})
		default:
			r.fates[m.Envelope.ID] = err
		}
	}
	wait = comeDue(s, wait, now, r.fates)
	for _, it := range wait {
		r.pending = append(r.pending, it.entry)
	}
	return r, nil
}

// comeDue retries too-early entries, in order, at the moment each stops being
// too early, for every such moment before the clock reaches to.
func comeDue(s *intent2.Session, wait []replayItem, to int64, fates map[string]error) []replayItem {
	for {
		at, found := to, false
		for _, it := range wait {
			if due := it.msg.Envelope.CreatedAt - social.MaxClockSkew; errors.Is(it.err, intent2.ErrTooEarly) && due <= at {
				at, found = due, true
			}
		}
		if !found {
			return wait
		}
		wait = drain(s, wait, at, fates)
	}
}

type replayItem struct {
	entry LogEntry
	msg   intent2.Message
	err   error // the last Apply error
}

const (
	fateDrop = iota
	fateRetry
	fateOK
)

func fate(err error) int {
	if err == nil {
		return fateOK
	}
	if errors.Is(err, intent2.ErrRejected) || errors.Is(err, intent2.ErrTooEarly) {
		return fateRetry
	}
	return fateDrop
}

func drain(s *intent2.Session, wait []replayItem, now int64, fates map[string]error) []replayItem {
	for pass, n := 0, len(wait)+1; pass < n; pass++ {
		progress := false
		kept := make([]replayItem, 0, len(wait))
		for _, it := range wait {
			it.err = s.Apply(it.msg, now)
			switch fate(it.err) {
			case fateOK:
				progress = true
				fates[it.msg.Envelope.ID] = nil
			case fateRetry:
				kept = append(kept, it)
			default:
				fates[it.msg.Envelope.ID] = it.err
			}
		}
		wait = kept
		if !progress {
			break
		}
	}
	return wait
}

// storedMessage builds a protocol message from the event id, author, and
// created_at plus Plain. Relay ciphertext in the event content is ignored,
// and the signature is not checked again.
func storedMessage(ent LogEntry) (intent2.Message, error) {
	var ev nostr.Event
	if err := json.Unmarshal(ent.Event, &ev); err != nil {
		return intent2.Message{}, err
	}
	if ev.ID == (nostr.ID{}) || ev.PubKey == (nostr.PubKey{}) {
		return intent2.Message{}, errors.New("intent store: event JSON has no id")
	}
	env, err := envelopeOf(&ev, string(ent.Plain))
	if err != nil {
		return intent2.Message{}, err
	}
	return intent2.Parse(env)
}

func responderOf(f SessionFile, author string) (string, error) {
	okPeer := social.ValidHex32(f.Responder) && social.ValidHex32(f.Peer)
	if okPeer && f.Side == 0 && f.Peer == f.Responder {
		return f.Responder, nil
	}
	if okPeer && f.Side == 1 && f.Peer == author {
		return f.Responder, nil
	}
	return "", errors.New("intent store: bad session side")
}
