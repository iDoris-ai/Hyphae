package intentcli

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"sort"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
)

// maxLog bounds a session log per author, so a peer cannot grow the state
// file without limit. Honest play stays far below it (16 counted messages per
// side, plus closing ones and voided accepts). Past it the log keeps that
// author's maxLog canonically earliest events, which is a function of the
// received set, so replicas holding the same events still agree; only a peer
// flooding its own session reaches it, and then only that peer's later events
// are left out (attack-only limit). A var for tests.
var maxLog = 128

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
		rec, ok := st.Records[f.IID]
		if !ok || rec.Reserved > 0 {
			return errors.New("intent store: session iid has no local record")
		}
		old, ok := st.Sessions[sessionName(key)]
		if !ok && f.Side == 0 && rec.Withdrawn > 0 { // rechecked under the lock: a withdraw may have run since route
			return errors.New("intent store: the intent was withdrawn")
		}
		peers := 0
		for _, other := range st.Sessions {
			if limit > 0 && !ok && other.IID == f.IID && other.Side == f.Side && liveSession(st, other) {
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
			if _, err := Replay(f, f.IntentObservedAt); err != nil {
				return err
			}
		case old.Side != f.Side || old.Peer != f.Peer || old.IID != f.IID:
			return errors.New("intent store: session file does not match the stored session")
		default:
			f.Intent, f.IntentObservedAt, f.Log = old.Intent, old.IntentObservedAt, old.Log
			f.RevealedSent = f.RevealedSent || old.RevealedSent
			f.Consent = old.Consent
		}
		st.Sessions[sessionName(key)] = f
		return nil
	})
}

// liveSession: mandate.peers counts concurrent sessions (01 §4.6), so a
// session stops counting once Declined, Withdrawn, Expired, or Confirmed with
// my reveal sent (or nothing of mine to reveal). One that does not replay counts.
func liveSession(st *identityState, f SessionFile) bool {
	s, err := Replay(f, nowFn())
	if err != nil {
		return true
	}
	switch s.StateAt(nowFn()) {
	case intent2.Declined, intent2.Withdrawn, intent2.Expired:
		return false
	case intent2.Confirmed:
		rec, err := intent2.ParseRecord(st.Records[f.IID].Record)
		return err != nil || !f.RevealedSent && s.Revealed(f.Side) == nil && len(confirmedRevealFields(rec)) > 0
	}
	return true
}

// SaveConsent stores the consent snapshot of a stored session.
func SaveConsent(sk nostr.SecretKey, key intent2.Key, consent json.RawMessage) error {
	return update(sk, func(st *identityState) error {
		f, ok := st.Sessions[sessionName(key)]
		if !ok {
			return os.ErrNotExist
		}
		f.Consent = consent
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
// (either direction) as read from a relay, to the session log. plain must be
// exactly ev's decrypted content and parse as a message for this session's
// intent. A repeated event ID changes nothing, except that a pending entry of
// mine is now known to be on a relay. Every other verified event is kept, also
// one the session refuses now: Replay folds the whole set, where it may count
// after all. On a full log the canonically last event is dropped, and if that
// is ev the append fails (see maxLog).
func AppendEvent(sk nostr.SecretKey, key intent2.Key, ev nostr.Event, plain []byte, observedAt int64) error {
	_, _, err := appendEvent(sk, key, ev, plain, observedAt, nil)
	return err
}

// ErrSessionChanged and ErrWouldNotCount are AppendOwn's refusals: the session
// moved since the caller decided, or the message would not count in it.
var (
	ErrSessionChanged = errors.New("intent store: the session changed meanwhile (another command or sync); nothing was sent, run `hyphae intent show` and try again")
	ErrWouldNotCount  = errors.New("intent store: the session would not count this message (see `hyphae intent show`); nothing was sent")
)

// AppendOwn logs ev, my own message not yet published, as Pending. It runs
// before any relay sees ev, under the store lock, and only if the decision
// still holds: every message that counts in the stored log is in basis (the
// AppliedIDs of the session the caller decided on), and ev counts in the fold
// of the log plus ev. So a second local process acting on the same session
// fails instead of sending, say, a confirm after my decline, and a crash after
// publishing cannot leave a sent message out of my own fold (01 §3.3 rule 8).
func AppendOwn(sk nostr.SecretKey, key intent2.Key, ev nostr.Event, plain []byte, now int64, basis []string) error {
	if basis == nil {
		basis = []string{}
	}
	_, _, err := appendEvent(sk, key, ev, plain, now, basis)
	return err
}

// MarkPublished clears Pending on my logged message id once a relay took it.
func MarkPublished(sk nostr.SecretKey, key intent2.Key, id string) error {
	return update(sk, func(st *identityState) error {
		f, ok := st.Sessions[sessionName(key)]
		if !ok {
			return os.ErrNotExist
		}
		for i, ent := range f.Log {
			if have, err := rawEventID(ent.Event); err == nil && have == id && ent.Pending {
				f.Log[i].Pending = false
				st.Sessions[sessionName(key)] = f
				return nil
			}
		}
		return errUnchanged
	})
}

// appendEvent: basis nil appends a relay copy; otherwise see AppendOwn.
// added reports that ev is new to the log; evicted that a full log dropped
// another entry to keep it, so the log no longer holds every message seen.
func appendEvent(sk nostr.SecretKey, key intent2.Key, ev nostr.Event, plain []byte, observedAt int64, basis []string) (added, evicted bool, err error) {
	if observedAt <= 0 {
		return false, false, errors.New("intent store: observed_at must be positive")
	}
	if err := signedIntent(&ev, wireevent.ClassIntentMsg); err != nil {
		return false, false, err
	}
	if len(plain) == 0 || len(plain) > social.MaxContentBytes {
		return false, false, errors.New("intent store: plain body is empty or too large")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return false, false, err
	}
	ent := LogEntry{Event: raw, Plain: append(json.RawMessage(nil), plain...), ObservedAt: observedAt, Pending: basis != nil}
	if msg, err := storedMessage(ent); err != nil || msg.Ref != key.Intent {
		return false, false, errors.New("intent store: plain body is not a message for this intent")
	}
	me := sk.Public().Hex()
	err = update(sk, func(st *identityState) error {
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
		for i, old := range f.Log {
			if have, err := rawEventID(old.Event); err == nil && have == ev.ID.Hex() {
				if !old.Pending || basis != nil {
					return errUnchanged
				}
				f.Log[i].Pending = false // a relay has it
				st.Sessions[sessionName(key)] = f
				return nil
			}
		}
		if basis != nil {
			if author != me {
				return errors.New("intent store: AppendOwn takes only my own messages")
			}
			s, err := Replay(f, observedAt)
			if err != nil {
				return err
			}
			for _, id := range s.AppliedIDs() {
				if !slices.Contains(basis, id) {
					return ErrSessionChanged
				}
			}
		}
		f.Log = append(f.Log, ent) // arrival order: sync reports the new tail
		last, n := len(f.Log)-1, 0 // ev's author's canonically last entry
		for i, old := range f.Log {
			if canon(old).Author == author {
				n++
				if canonicalLess(f.Log[last], old) {
					last = i
				}
			}
		}
		if n > maxLog {
			if last == len(f.Log)-1 || f.Log[last].Pending { // never drop a message only this log holds
				return errors.New("intent store: session log is full")
			}
			f.Log = slices.Delete(f.Log, last, last+1)
			evicted = true
		}
		if basis != nil {
			if s, err := Replay(f, observedAt); err != nil {
				return err
			} else if !slices.Contains(s.AppliedIDs(), ev.ID.Hex()) {
				return ErrWouldNotCount
			}
		}
		st.Sessions[sessionName(key)] = f
		added = true
		return nil
	})
	if err != nil {
		return false, false, err
	}
	return added, evicted, nil
}

// Replay rebuilds the session: intent2.Fold over every logged message, in
// canonical order whatever the log order. An entry that no longer parses is
// skipped. now is the caller's clock (see Fold).
func Replay(f SessionFile, now int64) (*intent2.Session, error) {
	_, env, err := openRawCard(f.Intent)
	if err != nil {
		return nil, err
	}
	msg, err := intent2.Parse(env)
	if err != nil {
		return nil, err
	}
	who, err := responderOf(f, env.Author)
	if err != nil {
		return nil, err
	}
	if f.IntentObservedAt <= 0 {
		return nil, errors.New("intent store: missing intent observed_at")
	}
	me := f.Responder
	if f.Side == 0 {
		me = env.Author
	}
	// Not before intent_observed_at: the card was checked then, when stored.
	// Fold must also keep every message I signed (reveal safety), also when my
	// clock has stepped back since: a message counts from created_at -
	// MaxClockSkew, so the clock is floored there and no further, and a peer
	// message dated after my latest one still waits.
	clock := max(now, f.IntentObservedAt)
	var msgs []intent2.Message
	for _, ent := range f.Log {
		if m, err := storedMessage(ent); err == nil {
			msgs = append(msgs, m)
			if m.Envelope.Author == me {
				clock = max(clock, m.Envelope.CreatedAt-social.MaxClockSkew)
			}
		}
	}
	return intent2.Fold(msg, who, msgs, clock)
}

type entryKey struct {
	ID        string `json:"id"`
	CreatedAt int64  `json:"created_at"`
	Author    string `json:"pubkey"`
}

func canon(ent LogEntry) (k entryKey) { _ = json.Unmarshal(ent.Event, &k); return k }

// canonicalLess orders log entries as Fold does: created_at, then event ID.
func canonicalLess(a, b LogEntry) bool {
	x, y := canon(a), canon(b)
	return x.CreatedAt < y.CreatedAt || x.CreatedAt == y.CreatedAt && x.ID < y.ID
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
