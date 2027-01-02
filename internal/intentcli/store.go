package intentcli

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// RecordFile is a local intent record and the card event that published it.
type RecordFile struct {
	IID       string
	Record    json.RawMessage
	Event     json.RawMessage
	Withdrawn int64 // when withdraw took the card down; 0 while it is up
}

// Records, the event-ID index, and sessions share one file per identity so a
// flock around the read-modify-write cannot update one without the others.
type identityState struct {
	Records  map[string]recordDisk  `json:"records,omitempty"`
	Index    map[string]string      `json:"index,omitempty"`
	Sessions map[string]SessionFile `json:"sessions,omitempty"`
}

type recordDisk struct {
	Record    json.RawMessage `json:"record"`
	Event     json.RawMessage `json:"event,omitempty"`
	Reserved  int64           `json:"reserved,omitempty"`  // ReserveIID time, until the card is saved
	Withdrawn int64           `json:"withdrawn,omitempty"` // MarkWithdrawn time
}

// stateLoc is where one identity's state lives and the AES-256-GCM key that
// seals it. The key is derived from the identity's secret key, so the state is
// as protected as the keystore entry that holds that key (01 §1: 加密落盘).
type stateLoc struct {
	dir    string
	key    []byte
	aad    []byte // the identity's hex pubkey: a state file moved to another identity's directory does not open
	legacy string // the plaintext state an earlier build wrote (intent/<hex>/state.json)
}

const stateFile = "state.bin"

var errUnchanged = errors.New("unchanged")

// SaveRecord stores rec and the intent card that published it, indexed by
// event ID. The card must be signed by sk, rec's principal.key, and carry
// rec's d tag. rec must validate at the card's created_at, and the card body
// must be exactly CardBody(rec) plus via, so nothing beyond the public
// projection is stored as a resendable event (01 §3.2, §4.1). A published
// intent cannot change (01 §3.4): saving the same record and card again is a
// no-op, and anything else for a stored iid is refused, except filling the
// slot ReserveIID took for the same record. Publishers call ReserveIID first.
func SaveRecord(sk nostr.SecretKey, rec, event []byte) error {
	r, err := intent2.ParseRecord(rec)
	if err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	me := sk.Public().Hex()
	if !hexChars(r.IID, 32) || r.Principal.Key != me {
		return errors.New("intent store: record needs a hex iid and principal.key of this identity")
	}
	ev, env, err := openRawCard(event)
	if err != nil {
		return err
	}
	if env.Author != me {
		return errors.New("intent store: card is not signed by this identity")
	}
	if ev.Tags.Find("d")[1] != cardD(sk, r.IID) {
		return errors.New("intent store: card d tag does not belong to this record")
	}
	if err := r.Validate(env.CreatedAt); err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	var body map[string]any
	dec := json.NewDecoder(bytes.NewReader(env.Content))
	dec.UseNumber()
	_ = dec.Decode(&body) // OpenCard parsed it
	delete(body, "via")
	if !sameJSON(body, CardBody(r)) {
		return errors.New("intent store: card body is not the record's public projection")
	}
	return update(sk, func(st *identityState) error {
		if old, ok := st.Records[r.IID]; ok && !(old.Reserved > 0 && bytes.Equal(old.Record, rec)) {
			_, oldEnv, err := openRawCard(old.Event)
			if err != nil || oldEnv.ID != env.ID || !bytes.Equal(old.Record, rec) {
				return errors.New("intent store: this intent is already published; withdraw it and publish a new record")
			}
			return errUnchanged
		}
		st.Records[r.IID] = recordDisk{Record: json.RawMessage(rec), Event: json.RawMessage(event)}
		st.Index[env.ID] = r.IID
		return nil
	})
}

// reserveTTL is how long a reservation holds without its card being saved;
// a publish takes seconds, so an older one is a crashed publisher's.
const reserveTTL = 10 * 60

// ReserveIID claims rec's iid before its card is signed and published, so two
// processes cannot both publish it. rec must validate at now. It fails if the
// iid is already published, used by another record, or reserved less than
// reserveTTL ago. SaveRecord fills the reservation with the same rec bytes; a
// caller whose ReserveIID failed must not sign or save.
func ReserveIID(sk nostr.SecretKey, rec []byte, now int64) error {
	r, err := intent2.ParseRecord(rec)
	if err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	if now <= 0 || !hexChars(r.IID, 32) || r.Principal.Key != sk.Public().Hex() {
		return errors.New("intent store: reservation needs a positive time, a hex iid and principal.key of this identity")
	}
	if err := r.Validate(now); err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	return update(sk, func(st *identityState) error {
		if old, ok := st.Records[r.IID]; ok && (old.Reserved == 0 || now-old.Reserved < reserveTTL) {
			return errors.New("intent store: iid is already published, reserved or used by another record")
		}
		st.Records[r.IID] = recordDisk{Record: json.RawMessage(rec), Reserved: now}
		return nil
	})
}

// CardBody is rec's public intent body (01 §3.2) without via, which the
// publisher adds ("agent" or "human").
func CardBody(r *intent2.Record) map[string]any {
	b := map[string]any{"v": 2, "type": "intent", "category": r.Category, "pv": r.PV, "summary": r.Summary, "expires_at": r.ExpiresAt}
	opt := map[string]any{"role": r.Role, "area": r.Area, "geo": r.Geo}
	for k, v := range opt {
		if v != "" {
			b[k] = v
		}
	}
	if r.Window != nil {
		b["window"] = r.Window
	}
	if r.Party != nil {
		b["party"] = r.Party
	}
	offer, need := r.Card()
	if len(offer) > 0 {
		b["offer"] = offer
	}
	if len(need) > 0 {
		b["need"] = need
	}
	return b
}

// sameJSON compares two values by their JSON encoding, numbers as written.
func sameJSON(a, b any) bool {
	norm := func(v any) any {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var out any
		if err := dec.Decode(&out); err != nil {
			return err
		}
		return out
	}
	return reflect.DeepEqual(norm(a), norm(b))
}

// LoadRecord reads the record saved for iid.
func LoadRecord(sk nostr.SecretKey, iid string) (RecordFile, error) {
	if !hexChars(iid, 32) {
		return RecordFile{}, errors.New("intent store: bad iid")
	}
	var out RecordFile
	err := view(sk, func(st *identityState) error {
		disk, ok := st.Records[iid]
		if !ok {
			return os.ErrNotExist
		}
		out = RecordFile{iid, disk.Record, disk.Event, disk.Withdrawn}
		return nil
	})
	return out, err
}

// MarkWithdrawn records that my published card for iid was withdrawn (01
// §3.4): no new session opens for it and publish never re-sends it.
func MarkWithdrawn(sk nostr.SecretKey, iid string, at int64) error {
	return update(sk, func(st *identityState) error {
		disk, ok := st.Records[iid]
		if !ok || len(disk.Event) == 0 {
			return os.ErrNotExist
		}
		if disk.Withdrawn > 0 {
			return errUnchanged
		}
		disk.Withdrawn = at
		st.Records[iid] = disk
		return nil
	})
}

// ListRecords returns saved records ordered by iid.
func ListRecords(sk nostr.SecretKey) ([]RecordFile, error) {
	var out []RecordFile
	err := view(sk, func(st *identityState) error {
		for iid, disk := range st.Records {
			out = append(out, RecordFile{iid, disk.Record, disk.Event, disk.Withdrawn})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].IID < out[j].IID })
		return nil
	})
	return out, err
}

// LookupIID maps a published intent event ID to the local record iid. An
// unknown event ID is an os.ErrNotExist error.
func LookupIID(sk nostr.SecretKey, eventID string) (string, error) {
	if !social.ValidHex32(eventID) {
		return "", errors.New("intent store: bad event id")
	}
	var iid string
	err := view(sk, func(st *identityState) error {
		var ok bool
		if iid, ok = st.Index[eventID]; !ok {
			return fmt.Errorf("intent store: unknown intent event: %w", os.ErrNotExist)
		}
		return nil
	})
	return iid, err
}

func openRawCard(raw json.RawMessage) (nostr.Event, social.Envelope, error) {
	var ev nostr.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		return ev, social.Envelope{}, err
	}
	env, err := OpenCard(&ev)
	return ev, env, err
}

func update(sk nostr.SecretKey, fn func(*identityState) error) error {
	return withState(sk, func(loc stateLoc, st *identityState) error {
		if err := fn(st); err != nil {
			if errors.Is(err, errUnchanged) {
				return nil
			}
			return err
		}
		return writeState(loc, st)
	})
}

func view(sk nostr.SecretKey, fn func(*identityState) error) error {
	return withState(sk, func(_ stateLoc, st *identityState) error { return fn(st) })
}

func withState(sk nostr.SecretKey, fn func(stateLoc, *identityState) error) error {
	if sk == (nostr.SecretKey{}) {
		return errors.New("intent store: no identity key")
	}
	pk := sk.Public()
	key, err := hkdf.Key(sha256.New, sk[:], nil, "hyphae-intent-state-v1", 32)
	if err != nil {
		return err
	}
	base := identity.GetKeyStorePath()
	loc := stateLoc{dir: filepath.Join(base, "intent", nip19.EncodeNpub(pk)), key: key, aad: []byte(pk.Hex()),
		legacy: filepath.Join(base, "intent", pk.Hex(), "state.json")}
	for _, path := range []string{base, filepath.Join(base, "intent"), loc.dir} {
		if err := mkdir0700(path); err != nil {
			return err
		}
	}
	return withFileLock(filepath.Join(loc.dir, "lock"), func() error {
		st, err := readState(loc)
		if err != nil {
			return err
		}
		return fn(loc, &st)
	})
}

func readState(loc stateLoc) (identityState, error) {
	st := identityState{Records: map[string]recordDisk{}, Index: map[string]string{}, Sessions: map[string]SessionFile{}}
	// A plaintext state.json from an earlier build of this experimental
	// store must not sit next to the encrypted one looking like an empty store.
	for _, old := range []string{filepath.Join(loc.dir, "state.json"), loc.legacy} {
		if _, err := os.Lstat(old); err == nil {
			return st, fmt.Errorf("intent store: plaintext state from an earlier build at %s; move it out of %s", old, filepath.Dir(old))
		}
	}
	data, err := readRegular(filepath.Join(loc.dir, stateFile))
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	gcm, err := stateCipher(loc.key)
	if err != nil {
		return st, err
	}
	n := gcm.NonceSize()
	if len(data) < n {
		return st, errors.New("intent store: state file is truncated")
	}
	plain, err := gcm.Open(nil, data[:n], data[n:], loc.aad)
	if err != nil {
		return st, errors.New("intent store: state file does not open with this identity's key (corrupt or tampered)")
	}
	// Strict: a field this binary does not know would be dropped on the next write.
	dec := json.NewDecoder(bytes.NewReader(plain))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&st); err != nil {
		return st, fmt.Errorf("intent store: state: %w", err)
	}
	if st.Records == nil {
		st.Records = map[string]recordDisk{}
	}
	if st.Index == nil {
		st.Index = map[string]string{}
	}
	if st.Sessions == nil {
		st.Sessions = map[string]SessionFile{}
	}
	return st, nil
}

func writeState(loc stateLoc, st *identityState) error {
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	gcm, err := stateCipher(loc.key)
	if err != nil {
		return err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	return writeAtomic(filepath.Join(loc.dir, stateFile), gcm.Seal(nonce, nonce, body, loc.aad))
}

func stateCipher(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// writeAtomic must run under the state lock: every writer holds it from
// CreateTemp to rename, so any temp file seen here is a crashed writer's.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	stale, _ := filepath.Glob(filepath.Join(dir, ".intent-*.tmp"))
	for _, p := range stale {
		_ = os.Remove(p)
	}
	f, err := os.CreateTemp(dir, ".intent-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if err := errors.Join(werr, serr, cerr); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	// Best effort, as for the keystore: the rename is done either way, but
	// without the directory fsync power loss could undo it.
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func mkdir0700(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

// LogEntry is one session message. Event is the relay event, whose content is
// NIP-44 ciphertext. Plain is the decrypted protocol body, checked at append
// to be exactly that ciphertext's plaintext. The state file is authenticated
// encryption, so replay reads Plain without decrypting or verifying again.
type LogEntry struct {
	Event      json.RawMessage `json:"event"`
	Plain      json.RawMessage `json:"plain"`
	ObservedAt int64           `json:"observed_at"`
	// Pending: my own message, logged before publishing, that no relay has
	// confirmed yet; sync publishes it again (AppendOwn).
	Pending bool `json:"pending,omitempty"`
}

// SessionFile is one session. Responder is the second half of the session key.
// Side 0's peer is that responder; side 1's peer is the intent author.
type SessionFile struct {
	Intent           json.RawMessage `json:"intent"`
	IntentObservedAt int64           `json:"intent_observed_at"`
	Side             int             `json:"side"`
	Peer             string          `json:"peer"`
	Responder        string          `json:"responder"`
	IID              string          `json:"iid"`
	Log              []LogEntry      `json:"log"`
	RevealedSent     bool            `json:"revealed_sent"`
	// Consent is what the person was shown at a human-gated accept
	// (consentSnapshot); only SaveConsent writes it, after that accept was sent.
	Consent json.RawMessage `json:"consent,omitempty"`
}

// ---- SaveRecordOnly (PR #420) ----

// SaveRecordOnly stores a record that has no published card of its own (a
// responder's record), leaving the event index untouched. rec must validate
// at now. Saving the same record-only bytes again is a no-op; a reserved,
// published or otherwise used iid is refused.
func SaveRecordOnly(sk nostr.SecretKey, rec []byte, now int64) error {
	r, err := intent2.ParseRecord(rec)
	if err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	if !hexChars(r.IID, 32) || r.Principal.Key != sk.Public().Hex() {
		return errors.New("intent store: record needs a hex iid and principal.key of this identity")
	}
	if err := r.Validate(now); err != nil {
		return fmt.Errorf("intent store: record: %w", err)
	}
	return update(sk, func(st *identityState) error {
		if old, ok := st.Records[r.IID]; ok {
			if len(old.Event) > 0 || old.Reserved != 0 || !sameRecordJSON(old.Record, rec) {
				return errors.New("intent store: iid is already reserved, published or used by another record")
			}
			return errUnchanged
		}
		st.Records[r.IID] = recordDisk{Record: json.RawMessage(rec)}
		return nil
	})
}
