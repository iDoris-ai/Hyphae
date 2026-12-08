package intentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// send runs the mandatory outgoing pipeline: build → Parse on the locally
// signed envelope (self-check) → the session must Apply it → Publish (≥1 relay
// ok) → AppendEvent with the plaintext. Nothing is sent if any check fails.
func (e *env) send(ctx context.Context, key intent2.Key, sess *intent2.Session, peerHex string, body map[string]any) (string, []string, error) {
	now := nowFn()
	plain, err := json.Marshal(body)
	if err != nil {
		return "", nil, err
	}
	peer, err := common.ParsePublicKey(peerHex)
	if err != nil {
		return "", nil, common.NewExitError(common.ErrCodeInvalidKey, err)
	}
	ev, err := BuildMessage(e.skHex, peer, plain, nostr.Timestamp(now))
	if err != nil {
		return "", nil, userErr(err)
	}
	// Self-check: parse the locally signed envelope carrying our own plaintext
	// (the relay copy is encrypted to the peer, so OpenMessage is not usable).
	opened, err := envelopeOf(ev, string(plain))
	if err != nil {
		return "", nil, err
	}
	msg, err := intent2.Parse(opened)
	if err != nil {
		return "", nil, userErr(fmt.Errorf("self-check: %w", err))
	}
	if err := sess.Apply(msg, now); err != nil {
		return "", nil, userErr(fmt.Errorf("refusing to send, session rejects it: %w", err))
	}
	ok, err := publishFn(ctx, e.relays, *ev)
	if err != nil {
		return "", nil, netErr(err)
	}
	if err := AppendEvent(e.meHex, key, *ev, plain, now); err != nil {
		return "", nil, err
	}
	return ev.ID.Hex(), ok, nil
}

// sessionRef resolves a CLI session id — any unique prefix of
// "<intent event id>-<responder hex>" — to the stored session.
func sessionRef(me, prefix string) (intent2.Key, SessionFile, error) {
	sessions, err := ListSessions(me)
	if err != nil {
		return intent2.Key{}, SessionFile{}, err
	}
	var found []SessionFile
	for _, f := range sessions {
		id, err := eventIDOf(f.Intent)
		if err != nil {
			continue
		}
		if strings.HasPrefix(id+"-"+f.Responder, prefix) {
			found = append(found, f)
		}
	}
	switch len(found) {
	case 0:
		return intent2.Key{}, SessionFile{}, userErr(fmt.Errorf("no session matches %q", prefix))
	case 1:
		f := found[0]
		id, _ := eventIDOf(f.Intent)
		return intent2.Key{Intent: id, Responder: f.Responder}, f, nil
	default:
		return intent2.Key{}, SessionFile{}, userErr(fmt.Errorf("session prefix %q is ambiguous (%d matches)", prefix, len(found)))
	}
}

// loadSessionState loads the session file and replays it.
func loadSessionState(me string, key intent2.Key) (SessionFile, *intent2.Session, error) {
	f, err := LoadSession(me, key)
	if err != nil {
		return SessionFile{}, nil, err
	}
	s, _, err := Replay(f)
	if err != nil {
		return SessionFile{}, nil, err
	}
	return f, s, nil
}

// recordOf loads the local record a session belongs to.
func recordOf(me string, f SessionFile) (*intent2.Record, error) {
	rf, err := LoadRecord(me, f.IID)
	if err != nil {
		return nil, err
	}
	return intent2.ParseRecord(rf.Record)
}

// eventIDOf extracts the event ID from a stored raw event.
func eventIDOf(raw json.RawMessage) (string, error) {
	var ev nostr.Event
	if json.Unmarshal(raw, &ev) != nil || ev.ID == (nostr.ID{}) || !social.ValidHex32(ev.ID.Hex()) {
		return "", errors.New("intent cli: event JSON has no id")
	}
	return ev.ID.Hex(), nil
}

// route maps an incoming message to its session key. Messages referencing an
// intent I authored go to (intent, sender); everything else is mine as the
// responder: (intent, me). A first respond for my own intent creates the
// side-0 session from my stored card.
func (e *env) route(msg intent2.Message, opened social.Envelope) (intent2.Key, error) {
	if iid, err := LookupIID(e.meHex, msg.Ref); err == nil {
		key := intent2.Key{Intent: msg.Ref, Responder: opened.Author}
		if _, err := LoadSession(e.meHex, key); os.IsNotExist(err) && msg.Type == "respond" {
			rf, err := LoadRecord(e.meHex, iid)
			if err != nil {
				return intent2.Key{}, err
			}
			f := SessionFile{Intent: rf.Event, IntentObservedAt: nowFn(), Side: 0,
				Peer: opened.Author, Responder: opened.Author, IID: iid}
			if err := SaveSession(e.meHex, f); err != nil {
				return intent2.Key{}, err
			}
		}
		return key, nil
	}
	return intent2.Key{Intent: msg.Ref, Responder: e.meHex}, nil
}
