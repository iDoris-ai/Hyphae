package intentcli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social"
)

// RecordFile is a local intent record and the card event that published it.
type RecordFile struct {
	IID    string
	Record json.RawMessage
	Event  json.RawMessage
}

// Records, the event-ID index, and sessions share one file per identity so a
// flock around the read-modify-write cannot update one without the others.
type identityState struct {
	Records  map[string]recordDisk  `json:"records,omitempty"`
	Index    map[string]string      `json:"index,omitempty"`
	Sessions map[string]SessionFile `json:"sessions,omitempty"`
}

type recordDisk struct {
	Record json.RawMessage `json:"record"`
	Event  json.RawMessage `json:"event"`
}

var errUnchanged = errors.New("unchanged")

// SaveRecord stores rec and its published intent event, indexed by event ID.
func SaveRecord(me string, rec, event []byte) error {
	iid, eventID, err := recordKey(rec, event)
	if err != nil {
		return err
	}
	return update(me, func(st *identityState) error {
		for id, mapped := range st.Index {
			if mapped == iid && id != eventID {
				delete(st.Index, id)
			}
		}
		st.Records[iid] = recordDisk{json.RawMessage(rec), json.RawMessage(event)}
		st.Index[eventID] = iid
		return nil
	})
}

// SaveRecordOnly stores a record that has no published card of its own (a
// responder's record), leaving the event index untouched.
func SaveRecordOnly(me string, rec []byte) error {
	var head struct {
		IID string `json:"iid"`
	}
	if json.Unmarshal(rec, &head) != nil || !hexChars(head.IID, 32) {
		return errors.New("intent store: bad iid")
	}
	return update(me, func(st *identityState) error {
		st.Records[head.IID] = recordDisk{Record: json.RawMessage(rec)}
		return nil
	})
}

// LoadRecord reads the record saved for iid.
func LoadRecord(me, iid string) (RecordFile, error) {
	if !hexChars(iid, 32) {
		return RecordFile{}, errors.New("intent store: bad iid")
	}
	var out RecordFile
	err := view(me, func(st *identityState) error {
		disk, ok := st.Records[iid]
		if !ok {
			return os.ErrNotExist
		}
		out = RecordFile{iid, disk.Record, disk.Event}
		return nil
	})
	return out, err
}

// ListRecords returns saved records ordered by iid.
func ListRecords(me string) ([]RecordFile, error) {
	var out []RecordFile
	err := view(me, func(st *identityState) error {
		for iid, disk := range st.Records {
			out = append(out, RecordFile{iid, disk.Record, disk.Event})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].IID < out[j].IID })
		return nil
	})
	return out, err
}

// LookupIID maps a published intent event ID to the local record iid.
func LookupIID(me, eventID string) (string, error) {
	if !social.ValidHex32(eventID) {
		return "", errors.New("intent store: bad event id")
	}
	var iid string
	err := view(me, func(st *identityState) error {
		var ok bool
		if iid, ok = st.Index[eventID]; !ok {
			return errors.New("intent store: unknown intent event")
		}
		return nil
	})
	return iid, err
}

func recordKey(rec, event []byte) (string, string, error) {
	var head struct {
		IID string `json:"iid"`
	}
	if json.Unmarshal(rec, &head) != nil || !hexChars(head.IID, 32) {
		return "", "", errors.New("intent store: bad iid")
	}
	env, err := openRawCard(event)
	if err != nil {
		return "", "", err
	}
	return head.IID, env.ID, nil
}

func openRawCard(raw json.RawMessage) (social.Envelope, error) {
	var ev nostr.Event
	if err := json.Unmarshal(raw, &ev); err != nil {
		return social.Envelope{}, err
	}
	return OpenCard(&ev)
}

func update(me string, fn func(*identityState) error) error {
	return withState(me, func(dir string, st *identityState) error {
		if err := fn(st); err != nil {
			if errors.Is(err, errUnchanged) {
				return nil
			}
			return err
		}
		return writeState(dir, st)
	})
}

func view(me string, fn func(*identityState) error) error {
	return withState(me, func(_ string, st *identityState) error { return fn(st) })
}

func withState(me string, fn func(string, *identityState) error) error {
	if !social.ValidHex32(me) {
		return errors.New("intent store: bad identity")
	}
	base := identity.GetKeyStorePath()
	dir := filepath.Join(base, "intent", me)
	for _, path := range []string{base, filepath.Join(base, "intent"), dir} {
		if err := mkdir0700(path); err != nil {
			return err
		}
	}
	return withFileLock(filepath.Join(dir, "lock"), func() error {
		st, err := readState(dir)
		if err != nil {
			return err
		}
		return fn(dir, &st)
	})
}

func readState(dir string) (identityState, error) {
	st := identityState{Records: map[string]recordDisk{}, Index: map[string]string{}, Sessions: map[string]SessionFile{}}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(data, &st); err != nil {
		return st, err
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

func writeState(dir string, st *identityState) error {
	body, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return writeAtomic(filepath.Join(dir, "state.json"), body)
}

func writeAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".intent-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, werr := f.Write(data)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if serr != nil {
		return serr
	}
	if cerr != nil {
		return cerr
	}
	if err := os.Chmod(tmp, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func mkdir0700(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	return os.Chmod(path, 0700)
}

// LogEntry is one session message. Event is the relay event, whose content is
// NIP-44 ciphertext. Plain is the decrypted protocol body. Replay has no key,
// so it reads Plain and does not decrypt or check the signature again.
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
	// PreApproved records a proposal whose human accept also covers the later
	// confirm (01 §4.4), so sync can send confirm automatically once Matched.
	PreApproved string `json:"pre_approved,omitempty"`
}
