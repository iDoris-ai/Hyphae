package intentcli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
)

const maxPending = 64

// maxAhead bounds how far past its observation an event may be dated: more is
// not clock skew, and such an entry would hold a pending slot for that long.
const maxAhead = 24 * 60 * 60

// maxLog bounds a session log: applied, pending and dropped entries alike, so
// a peer cannot grow the state file without limit. A var for tests.
var maxLog = 256

// SaveSession creates a session named by its intent event ID and responder,
// or updates a stored one. Only AppendEvent extends a log: a stored session
// keeps its log, intent and intent_observed_at, and revealed_sent never goes
// back to false, so saving a copy loaded before another process appended
// cannot drop entries. A new session must start with an empty log.
func SaveSession(sk nostr.SecretKey, f SessionFile) error { return saveSession(sk, f, 0) }

// ErrPeerLimit is CreateSession's refusal once the iid has maxPeers sessions.
var ErrPeerLimit = errors.New("intent store: the intent has reached its peer limit")

// CreateSession creates f only if its session does not exist yet (os.ErrExist
// otherwise) and fewer than maxPeers sessions use its iid on its side
// (ErrPeerLimit otherwise; maxPeers <= 0 means no limit). The check and the
// write share one lock, so two processes cannot both take the last slot.
func CreateSession(sk nostr.SecretKey, f SessionFile, maxPeers int) error {
	if maxPeers <= 0 {
		maxPeers = -1
	}
	return saveSession(sk, f, maxPeers)
}

// saveSession: limit 0 saves (create or update); otherwise create only.
func saveSession(sk nostr.SecretKey, f SessionFile, limit int) error {
	if err := checkSession(sk, f); err != nil {
		return err
	}
	key, err := f.key()
	if err != nil {
		return err
	}
	return update(sk, func(st *identityState) error {
		// Each side's iid names a local record: the author's published one, or
		// the responder's own, whose fields it may disclose. A reservation is
		// not one yet.
		if rec, ok := st.Records[f.IID]; !ok || rec.Reserved > 0 {
			return errors.New("intent store: session iid has no local record")
		}
		old, ok := st.Sessions[sessionName(key)]
		peers := 0
		for _, other := range st.Sessions {
			if other.IID == f.IID && other.Side == f.Side {
				peers++
			}
		}
		switch {
		case limit != 0 && ok:
			return os.ErrExist
		case limit > 0 && peers >= limit:
			return ErrPeerLimit
		case !ok && len(f.Log) > 0:
			return errors.New("intent store: a new session starts with an empty log")
		case !ok:
			// intent_observed_at is frozen once stored: a card that is still
			// too early for it (ErrTooEarly) would never replay. Save it later.
			if _, err := replay(f, f.IntentObservedAt); err != nil {
				return err
			}
		case old.Side != f.Side || old.Peer != f.Peer || old.IID != f.IID:
			return errors.New("intent store: session file does not match the stored session")
		default:
			f.Intent, f.IntentObservedAt, f.Log = old.Intent, old.IntentObservedAt, old.Log
			f.RevealedSent = f.RevealedSent || old.RevealedSent
		}
		st.Sessions[sessionName(key)] = f
		return nil
	})
}

// LoadSession reads the session named by key.
func LoadSession(sk nostr.SecretKey, key intent2.Key) (SessionFile, error) {
	if !social.ValidHex32(key.Intent) || !social.ValidHex32(key.Responder) {
		return SessionFile{}, errors.New("intent store: bad session key")
	}
	var f SessionFile
	err := view(sk, func(st *identityState) error {
		var ok bool
		if f, ok = st.Sessions[sessionName(key)]; !ok {
			return os.ErrNotExist
		}
		return nil
	})
	return f, err
}

// ListSessions returns every session, ordered by intent id then responder.
func ListSessions(sk nostr.SecretKey) ([]SessionFile, error) {
	var out []SessionFile
	err := view(sk, func(st *identityState) error {
		names := make([]string, 0, len(st.Sessions))
		for name := range st.Sessions {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			out = append(out, st.Sessions[name])
		}
		return nil
	})
	return out, err
}

// AppendEvent adds ev, an intent message between sk and the session's peer
// (either direction), to the session log. plain must be exactly ev's decrypted
// content and parse as a message for this session's intent, dated at most
// maxAhead past observedAt. A repeated event ID changes nothing. Events that
// do not apply stay stored, void ones (ErrVoid) included, except when the
// session is over or the event is past expires_at (ErrTerminal, ErrExpired);
// Replay drops void entries. The append fails once more than maxPending would
// be pending at observedAt, or when the log is full (maxLog) and the event does
// not apply, so void events from a peer can fill the log but never block an
// event that applies.
func AppendEvent(sk nostr.SecretKey, key intent2.Key, ev nostr.Event, plain []byte, observedAt int64) error {
	if observedAt <= 0 {
		return errors.New("intent store: observed_at must be positive")
	}
	if err := signedIntent(&ev, wireevent.ClassIntentMsg); err != nil {
		return err
	}
	if len(plain) == 0 || len(plain) > social.MaxContentBytes {
		return errors.New("intent store: plain body is empty or too large")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if int64(ev.CreatedAt) > observedAt+maxAhead {
		return errors.New("intent store: event is dated too far ahead to be clock skew")
	}
	ent := LogEntry{Event: raw, Plain: append(json.RawMessage(nil), plain...), ObservedAt: observedAt}
	if msg, err := storedMessage(ent); err != nil || msg.Ref != key.Intent {
		return errors.New("intent store: plain body is not a message for this intent")
	}
	me := sk.Public().Hex()
	return update(sk, func(st *identityState) error {
		f, ok := st.Sessions[sessionName(key)]
		if !ok {
			return os.ErrNotExist
		}
		if got, err := f.key(); err != nil || got != key {
			return errors.New("intent store: session key does not match the file")
		}
		author, to := ev.PubKey.Hex(), ev.Tags.Find("p")[1]
		other := author
		switch {
		case author == f.Peer && to == me:
		case author == me && to == f.Peer:
			other = to
		default:
			return errors.New("intent store: event is not between this session's parties")
		}
		otherPK, err := nostr.PubKeyFromHex(other)
		if err != nil {
			return err
		}
		if got, err := crypto.DecryptMessage(ev.Content, sk, otherPK); err != nil || got != string(plain) {
			return errors.New("intent store: plain body is not this event's content")
		}
		for _, old := range f.Log {
			if have, err := rawEventID(old.Event); err == nil && have == ev.ID.Hex() {
				return errUnchanged
			}
		}
		f.Log = append(f.Log, ent)
		r, err := replay(f, observedAt)
		fateErr, done := r.fates[ev.ID.Hex()]
		switch {
		case err != nil:
			return err
		case errors.Is(fateErr, intent2.ErrTerminal) || errors.Is(fateErr, intent2.ErrExpired):
			// It can never apply; storing it would only fill the log.
			return fmt.Errorf("intent store: event can never apply: %w", fateErr)
		case len(r.pending) > maxPending:
			return errors.New("intent store: pending log is full")
		case len(f.Log) > maxLog && !(done && fateErr == nil):
			return errors.New("intent store: session log is full")
		}
		st.Sessions[sessionName(key)] = f
		return nil
	})
}

// Replay rebuilds the session. Entries apply in log order from each event's
// id, author, and created_at plus Plain. The clock is local and monotone: each
// entry runs at the latest observed_at seen so far, and a buffered entry that
// becomes applicable runs at the time of the entry that unblocked it (the
// Matched deadline itself comes from signed times). A too-early entry is retried
// at the moment it stops being too early (created_at - MaxClockSkew), before
// any later entry and up to now, the caller's clock; so the result depends on
// now only through which too-early entries have come due. ErrRejected and
// ErrTooEarly stay pending and are retried after each later success or void
// verdict (a void proposal voids accepts of it that wait) until a pass makes
// no progress. ErrVoid and any other error are dropped.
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
			if errors.Is(err, intent2.ErrVoid) { // waiting accepts of a void proposal are void now
				wait = drain(s, wait, clock, r.fates)
			}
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
				// A void entry changes no state but may void others that wait on it.
				progress = progress || errors.Is(it.err, intent2.ErrVoid)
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

// checkSession requires sk to be one party: side 0 is the intent author, whose
// own iid derives the card's d tag; side 1 is the responder.
func checkSession(sk nostr.SecretKey, f SessionFile) error {
	ev, env, err := openRawCard(f.Intent)
	if err != nil {
		return err
	}
	if _, err = responderOf(f, env.Author); err != nil {
		return err
	}
	if !hexChars(f.IID, 32) || f.IntentObservedAt <= 0 {
		return errors.New("intent store: session needs an iid and intent_observed_at")
	}
	me := sk.Public().Hex()
	mine := f.Peer != me && (f.Side == 0 && env.Author == me && ev.Tags.Find("d")[1] == cardD(sk, f.IID) ||
		f.Side == 1 && f.Responder == me)
	if !mine {
		return errors.New("intent store: this identity is not that side of the session")
	}
	return nil
}

func (f SessionFile) key() (intent2.Key, error) {
	id, err := rawEventID(f.Intent)
	if err != nil {
		return intent2.Key{}, err
	}
	return intent2.Key{Intent: id, Responder: f.Responder}, nil
}

func sessionName(key intent2.Key) string { return key.Intent + "-" + key.Responder }

func rawEventID(raw json.RawMessage) (string, error) {
	var ev nostr.Event
	if json.Unmarshal(raw, &ev) != nil || ev.ID == (nostr.ID{}) || !social.ValidHex32(ev.ID.Hex()) {
		return "", errors.New("intent store: event JSON has no id")
	}
	return ev.ID.Hex(), nil
}
