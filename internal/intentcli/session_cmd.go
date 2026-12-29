package intentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
	"github.com/iDoris-ai/hyphae/internal/storage"
)

// send runs the mandatory outgoing pipeline: build → Parse on the locally
// signed envelope (self-check) → the session must Apply it → AppendOwn, which
// checks again against the stored log under the store lock and logs it as
// pending → Publish (≥1 relay ok) → MarkPublished. Nothing is sent if any
// check fails; a message logged but not published is sent again by sync.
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
	if blocked, err := peerBlocked(e.meHex, peerHex); err != nil || blocked {
		return "", nil, errors.Join(err, refuseBlocked(blocked))
	}
	basis := sess.AppliedIDs() // what this decision saw, before Apply changes sess
	if err := sess.Apply(msg, now); err != nil {
		return "", nil, userErr(fmt.Errorf("refusing to send, session rejects it: %w", err))
	}
	if err := AppendOwn(e.sk, key, *ev, plain, now, basis); errors.Is(err, ErrSessionChanged) || errors.Is(err, ErrWouldNotCount) {
		return "", nil, userErr(err)
	} else if err != nil {
		return "", nil, err
	}
	ok, err := publishFn(ctx, e.relays, *ev)
	if err != nil {
		return "", nil, netErr(fmt.Errorf("message %s is logged but no relay took it (%w); do not run this command again, `hyphae intent sync` sends it", ev.ID.Hex(), err))
	}
	_ = MarkPublished(e.sk, key, ev.ID.Hex()) // if this fails, sync republishes the same event: harmless
	return ev.ID.Hex(), ok, nil
}

// sessionRef resolves a CLI session id — any unique prefix of
// "<intent event id>-<responder hex>" — to the stored session.
func sessionRef(sk nostr.SecretKey, prefix string) (intent2.Key, SessionFile, error) {
	if prefix == "" {
		return intent2.Key{}, SessionFile{}, userErr(errors.New("want a session id (see `hyphae intent list`)"))
	}
	sessions, err := ListSessions(sk)
	if err != nil {
		return intent2.Key{}, SessionFile{}, err
	}
	var found []SessionFile
	var broken error
	for _, f := range sessions {
		id, err := eventIDOf(f.Intent)
		if err != nil {
			broken = err
			continue
		}
		if strings.HasPrefix(id+"-"+f.Responder, prefix) {
			found = append(found, f)
		}
	}
	if broken != nil && len(prefix) != 64+1+64 { // a broken entry could make a prefix look unique
		return intent2.Key{}, SessionFile{}, fmt.Errorf("a stored session is unreadable (%w); give the full session id", broken)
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
func loadSessionState(sk nostr.SecretKey, key intent2.Key) (SessionFile, *intent2.Session, error) {
	f, err := LoadSession(sk, key)
	if err != nil {
		return SessionFile{}, nil, err
	}
	s, err := Replay(f, nowFn())
	if err != nil {
		return SessionFile{}, nil, err
	}
	return f, s, nil
}

// recordOf loads the local record a session belongs to; its scenario must be
// one this binary supports.
func recordOf(sk nostr.SecretKey, f SessionFile) (*intent2.Record, error) {
	rf, err := LoadRecord(sk, f.IID)
	if err != nil {
		return nil, err
	}
	rec, err := intent2.ParseRecord(rf.Record)
	if err != nil {
		return nil, err
	}
	if _, ok := intent2.Lookup(rec.Category, rec.PV); !ok {
		return nil, userErr(fmt.Errorf("scenario %s pv %d is not supported", rec.Category, rec.PV))
	}
	return rec, nil
}

// peerState is the stored relation to peer (zero: stranger). A friend block
// also stops protocol messages (01 §4.6).
func peerState(meHex, peerHex string) (contact.State, error) {
	mePK, err := common.ParsePublicKey(meHex)
	if err != nil {
		return 0, err
	}
	peerPK, err := common.ParsePublicKey(peerHex)
	if err != nil {
		return 0, err
	}
	db, err := storage.OpenDB()
	if err != nil {
		return 0, err
	}
	defer func() { _ = db.Close() }()
	p, err := storage.NewRelationStore(db).Get(common.EncodeNpub(mePK), common.EncodeNpub(peerPK))
	return p.Relation.State, err
}

// reserveStrangerSession counts a session I open with a stranger toward the
// daily limit of new strangers (README decision 4, 01 §4.6). Only the side
// that opens the session counts, as with a first direct message; my own
// identities, contacts and friends are exempt. The slot is spent even if the
// respond then fails to go out; retrying the same session costs nothing more.
func (e *env) reserveStrangerSession(key intent2.Key, peerHex string) error {
	mePK, err := common.ParsePublicKey(e.meHex)
	if err != nil {
		return err
	}
	peerPK, err := common.ParsePublicKey(peerHex)
	if err != nil {
		return err
	}
	// My own identities count as contacts: exempt, but a stored block holds.
	peer, isContact := common.EncodeNpub(peerPK), false
	for _, id := range e.ks.Identities {
		isContact = isContact || id.Npub == peer
	}
	for _, c := range e.ks.Contacts {
		isContact = isContact || c.Npub == peer
	}
	db, err := storage.OpenDB()
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	err = storage.NewRelationStore(db).ReserveInitiation(common.EncodeNpub(mePK), peer, sessionName(key), isContact, nowFn())
	return storage.SendRefusal(err, peer)
}

func peerBlocked(meHex, peerHex string) (bool, error) {
	st, err := peerState(meHex, peerHex)
	return err == nil && st == contact.Blocked, err
}

func refuseBlocked(blocked bool) error {
	if !blocked {
		return nil
	}
	return common.NewExitError(common.ErrCodePeerBlocked, errors.New("this peer is blocked"))
}

// eventIDOf extracts the event ID from a stored raw event.
func eventIDOf(raw json.RawMessage) (string, error) {
	var ev nostr.Event
	if json.Unmarshal(raw, &ev) != nil || ev.ID == (nostr.ID{}) || !social.ValidHex32(ev.ID.Hex()) {
		return "", errors.New("intent cli: event JSON has no id")
	}
	return ev.ID.Hex(), nil
}

// route maps a message to its session key; other is the counterparty (the
// author of an incoming message, the p tag of one of mine). Messages
// referencing an intent I authored go to (intent, other); everything else is
// mine as the responder: (intent, me). A first incoming respond for my own
// intent creates the side-0 session from my stored card, within mandate.peers.
func (e *env) route(msg intent2.Message, other string, mine bool) (intent2.Key, error) {
	if !mine { // a blocked peer's messages are not applied (01 §4.6)
		if blocked, err := peerBlocked(e.meHex, other); err != nil || blocked {
			return intent2.Key{}, errors.Join(err, refuseBlocked(blocked))
		}
	}
	iid, err := LookupIID(e.sk, msg.Ref)
	if errors.Is(err, os.ErrNotExist) { // not one of my intents: I am the responder
		return intent2.Key{Intent: msg.Ref, Responder: e.meHex}, nil
	} else if err != nil {
		return intent2.Key{}, err
	}
	key := intent2.Key{Intent: msg.Ref, Responder: other}
	if _, err := LoadSession(e.sk, key); !os.IsNotExist(err) || mine || msg.Type != "respond" {
		return key, err
	}
	if other == e.meHex {
		return intent2.Key{}, errors.New("cannot respond to my own intent")
	}
	rf, err := LoadRecord(e.sk, iid)
	if err != nil {
		return intent2.Key{}, err
	}
	rec, err := intent2.ParseRecord(rf.Record)
	if err != nil {
		return intent2.Key{}, err
	}
	if msg.Envelope.CreatedAt > rec.ExpiresAt { // same boundary as the session
		return intent2.Key{}, fmt.Errorf("respond to intent %s was sent after it expired", msg.Ref)
	}
	if rec.Mandate.Gate.FriendsOnly {
		if st, err := peerState(e.meHex, other); err != nil || st != contact.Friend {
			return intent2.Key{}, errors.Join(err, errors.New("gate.friends_only: respond from a non-friend dropped"))
		}
	}
	// The peers count and the write share the store lock (mandate.peers).
	f := SessionFile{Intent: rf.Event, IntentObservedAt: nowFn(), Side: 0, Peer: other, Responder: other, IID: iid}
	if err := CreateSession(e.sk, f, rec.Mandate.Peers); err != nil && !errors.Is(err, os.ErrExist) {
		return intent2.Key{}, err
	}
	return key, nil
}

// republish sends again my logged messages of the session that no relay has
// confirmed (a publish that failed, or a crash between AppendOwn and
// publish), as long as they still count in the current fold and the peer is
// not blocked; the others stay pending. The same signed event goes out, so a
// relay that already has it changes nothing.
func (e *env) republish(ctx context.Context, key intent2.Key) (sent []string, err error) {
	f, sess, err := loadSessionState(e.sk, key)
	if err != nil || !hasPending(f, nil) {
		return nil, err
	}
	if blocked, err := peerBlocked(e.meHex, f.Peer); err != nil || blocked {
		return nil, errors.Join(err, refuseBlocked(blocked))
	}
	counts := sess.AppliedIDs()
	for _, ent := range f.Log {
		var ev nostr.Event
		if !ent.Pending {
			continue
		} else if json.Unmarshal(ent.Event, &ev) != nil {
			err = errors.Join(err, errors.New("a pending message is unreadable"))
		} else if !slices.Contains(counts, ev.ID.Hex()) {
			continue // no longer counts: never sent
		} else if _, perr := publishFn(ctx, e.relays, ev); perr != nil {
			err = errors.Join(err, netErr(fmt.Errorf("message %s: %w", ev.ID.Hex(), perr)))
		} else if merr := MarkPublished(e.sk, key, ev.ID.Hex()); merr != nil {
			err = errors.Join(err, merr)
		} else {
			sent = append(sent, ev.ID.Hex())
		}
	}
	return sent, err
}

// loggedNotSent: send's error for a message it logged but no relay took.
func loggedNotSent(err error) bool {
	var ee *common.ExitError
	return errors.As(err, &ee) && ee.Code == common.ErrCodeNetwork
}

// hasPending: the log holds a pending message of mine (one in counts, when
// counts is not nil).
func hasPending(f SessionFile, counts []string) bool {
	for _, ent := range f.Log {
		if id, err := rawEventID(ent.Event); err == nil && ent.Pending && (counts == nil || slices.Contains(counts, id)) {
			return true
		}
	}
	return false
}
