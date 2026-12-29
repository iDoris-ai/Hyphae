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

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

// Records, the event-ID index, and sessions share one file per identity so a
// flock around the read-modify-write cannot update one without the others.
type identityState struct {
	Records  map[string]recordDisk  `json:"records,omitempty"`
	Index    map[string]string      `json:"index,omitempty"`
	Sessions map[string]SessionFile `json:"sessions,omitempty"`
}

type recordDisk struct {
	Record   json.RawMessage `json:"record"`
	Event    json.RawMessage `json:"event,omitempty"`
	Reserved int64           `json:"reserved,omitempty"` // ReserveIID time, until the card is saved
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
}
