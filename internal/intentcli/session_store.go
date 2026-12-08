package intentcli

import (
	"encoding/json"
	"errors"
	"os"
	"sort"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/wireevent"
)

const maxPending = 64

// SaveSession writes a session named by its intent event ID and responder.
func SaveSession(me string, f SessionFile) error {
	if err := checkSession(f); err != nil {
		return err
	}
	key, err := f.key()
	if err != nil {
		return err
	}
	return update(me, func(st *identityState) error {
		st.Sessions[sessionName(key)] = f
		return nil
	})
}

// LoadSession reads the session named by key.
func LoadSession(me string, key intent2.Key) (SessionFile, error) {
	if !social.ValidHex32(key.Intent) || !social.ValidHex32(key.Responder) {
		return SessionFile{}, errors.New("intent store: bad session key")
	}
	var f SessionFile
	err := view(me, func(st *identityState) error {
		var ok bool
		if f, ok = st.Sessions[sessionName(key)]; !ok {
			return os.ErrNotExist
		}
		return nil
	})
	return f, err
}

// ListSessions returns every session, ordered by intent id then responder.
func ListSessions(me string) ([]SessionFile, error) {
	var out []SessionFile
	err := view(me, func(st *identityState) error {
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

// AppendEvent adds ev and its decrypted protocol body to the session log.
// A repeated event ID is a no-op. Rejected events stay stored, and at most
// maxPending of them stay retryable.
func AppendEvent(me string, key intent2.Key, ev nostr.Event, plain []byte, observedAt int64) error {
	if observedAt <= 0 || ev.Kind != wireevent.Kind30078 || !ev.CheckID() || !ev.VerifySignature() {
		return errors.New("intent store: event must be signed and observed at a positive time")
	}
	if class, err := wireevent.Classify30078(ev.Tags); err != nil || class != wireevent.ClassIntentMsg {
		return errors.New("intent store: event is not an intent message")
	}
	if len(plain) == 0 || len(plain) > social.MaxContentBytes {
		return errors.New("intent store: plain body is empty or too large")
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	body := make(json.RawMessage, len(plain))
	copy(body, plain)
	return update(me, func(st *identityState) error {
		f, ok := st.Sessions[sessionName(key)]
		if !ok {
			return os.ErrNotExist
		}
		if got, err := f.key(); err != nil || got != key {
			return errors.New("intent store: session key does not match the file")
		}
		for _, ent := range f.Log {
			if have, err := rawEventID(ent.Event); err == nil && have == ev.ID.Hex() {
				return errUnchanged
			}
		}
		f.Log = append(f.Log, LogEntry{Event: raw, Plain: body, ObservedAt: observedAt})
		if _, pending, err := replay(f); err != nil {
			return err
		} else if len(pending) > maxPending {
			return errors.New("intent store: pending log is full")
		}
		st.Sessions[sessionName(key)] = f
		return nil
	})
}

// Replay rebuilds the session. Entries apply in order from each event's id,
// author, and created_at plus Plain. The signature is not checked again; it
// was verified at append. ErrRejected and ErrTooEarly stay pending and are
// retried after each later success until a pass makes no progress. ErrVoid
// and any other error are dropped. Pending is capped at 64.
func Replay(f SessionFile) (*intent2.Session, []LogEntry, error) {
	s, pending, err := replay(f)
	if err != nil || len(pending) <= maxPending {
		return s, pending, err
	}
	return s, pending[:maxPending], nil
}

type replayItem struct {
	entry LogEntry
	msg   intent2.Message
}

func replay(f SessionFile) (*intent2.Session, []LogEntry, error) {
	env, err := openRawCard(f.Intent)
	if err != nil {
		return nil, nil, err
	}
	msg, err := intent2.Parse(env)
	if err != nil {
		return nil, nil, err
	}
	who, err := responderOf(f, env.Author)
	if err != nil {
		return nil, nil, err
	}
	if f.IntentObservedAt <= 0 {
		return nil, nil, errors.New("intent store: missing intent observed_at")
	}
	s, err := intent2.NewSession(msg, who, f.IntentObservedAt)
	if err != nil {
		return nil, nil, err
	}
	var items, wait []replayItem
	for _, ent := range f.Log {
		if m, err := storedMessage(ent); err == nil {
			items = append(items, replayItem{ent, m})
		}
	}
	for _, it := range items {
		switch fate(s.Apply(it.msg, it.entry.ObservedAt)) {
		case fateOK:
			wait = drain(s, wait)
		case fateRetry:
			wait = append(wait, it)
		}
	}
	out := make([]LogEntry, len(wait))
	for i, it := range wait {
		out[i] = it.entry
	}
	return s, out, nil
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

func drain(s *intent2.Session, wait []replayItem) []replayItem {
	for pass, n := 0, len(wait)+1; pass < n; pass++ {
		progress := false
		kept := make([]replayItem, 0, len(wait))
		for _, it := range wait {
			switch fate(s.Apply(it.msg, it.entry.ObservedAt)) {
			case fateOK:
				progress = true
			case fateRetry:
				kept = append(kept, it)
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

func checkSession(f SessionFile) error {
	env, err := openRawCard(f.Intent)
	if err != nil {
		return err
	}
	if _, err = responderOf(f, env.Author); err != nil {
		return err
	}
	if !hexChars(f.IID, 32) || f.IntentObservedAt <= 0 {
		return errors.New("intent store: session needs an iid and intent_observed_at")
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
