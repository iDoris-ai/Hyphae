package intentcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func TestStoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	me := alice
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCard(t, alice, iid, now)
	rec := recJSON(me, iid, "")
	rawCard, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveRecord(me, rec, rawCard); err != nil {
		t.Fatal(err)
	}
	got, err := LoadRecord(me, iid)
	if err != nil || string(got.Record) == "" || got.IID != iid {
		t.Fatalf("load %+v %v", got, err)
	}
	if id, err := LookupIID(me, card.ID.Hex()); err != nil || id != iid {
		t.Fatalf("lookup %s %v", id, err)
	}
	listed, err := ListRecords(me)
	if err != nil || len(listed) != 1 || listed[0].IID != iid {
		t.Fatalf("list %+v %v", listed, err)
	}
	// Retrying the same save is a no-op; a published intent cannot change.
	if err := SaveRecord(me, rec, rawCard); err != nil {
		t.Fatalf("same record and card again: %v", err)
	}
	again := mustCard(t, alice, iid, now+1)
	rawAgain, _ := json.Marshal(again)
	if err := SaveRecord(me, rec, rawAgain); err == nil {
		t.Fatal("re-signed card saved over a published intent")
	}
	if err := SaveRecord(me, recJSON(me, iid, `,"goal":"changed"`), rawCard); err == nil {
		t.Fatal("changed record saved over a published intent")
	}
	if id, err := LookupIID(me, card.ID.Hex()); err != nil || id != iid {
		t.Fatalf("event lookup %s %v", id, err)
	}
	if got, _ := LoadRecord(me, iid); !bytes.Equal(got.Record, rec) {
		t.Fatalf("stored record changed: %s", got.Record)
	}
	if _, err := LookupIID(me, strings.Repeat("0", 64)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unknown event: %v, want os.ErrNotExist", err)
	}

	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	assertPerm(t, dir, 0700)
	assertPerm(t, filepath.Join(dir, stateFile), 0600)
	assertPerm(t, filepath.Join(dir, "lock"), 0600)
}

func TestBadIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := SaveRecord(nostr.SecretKey{}, []byte(`{"iid":"`+strings.Repeat("a", 32)+`"}`), []byte(`{}`)); err == nil {
		t.Fatal("zero identity key accepted")
	}
}

func TestSaveRecordChecksSignerAndD(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice, bob := nostr.Generate(), nostr.Generate()
	iid, other := strings.Repeat("ab", 16), strings.Repeat("cd", 16)
	rec := recJSON(alice, iid, "")
	if err := SaveRecord(bob, rec, func() []byte { b, _ := json.Marshal(mustCard(t, bob, iid, 1_700_000_000)); return b }()); err == nil {
		t.Fatal("record of another principal saved")
	}
	bobCard, _ := json.Marshal(mustCard(t, bob, iid, 1_700_000_000))
	if err := SaveRecord(alice, rec, bobCard); err == nil {
		t.Fatal("card signed by another identity saved")
	}
	otherCard, _ := json.Marshal(mustCard(t, alice, other, 1_700_000_000))
	if err := SaveRecord(alice, rec, otherCard); err == nil {
		t.Fatal("card of another iid saved")
	}
	if err := SaveRecord(alice, []byte(`{"iid":"`+iid+`","iid":"`+other+`"}`), otherCard); err == nil {
		t.Fatal("record with a duplicate key saved")
	}
	if got, _ := ListRecords(alice); len(got) != 0 {
		t.Fatalf("rejected records stored: %+v", got)
	}
}

func TestStateEncryptedAtRest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	card, _ := json.Marshal(mustCard(t, alice, iid, 1_700_000_000))
	secret := "bottom-price-450000"
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, ".intent-123.tmp")
	if err := os.WriteFile(orphan, []byte("left by a crashed writer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecord(alice, recJSON(alice, iid, `,"goal":"`+secret+`"`), card); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan temp file kept: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(iid)) {
		t.Fatal("state file holds plaintext")
	}
	data[len(data)-1] ^= 1
	if err := os.WriteFile(filepath.Join(dir, stateFile), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRecord(alice, iid); err == nil {
		t.Fatal("tampered state opened")
	}
}

func mustCard(t *testing.T, sk nostr.SecretKey, iid string, now nostr.Timestamp) *nostr.Event {
	t.Helper()
	return mustCardExp(t, sk, iid, now, int64(now)+3600)
}

// mustCardExp publishes recordFor(sk, iid, now, exp)'s public projection.
func mustCardExp(t *testing.T, sk nostr.SecretKey, iid string, now nostr.Timestamp, exp int64) *nostr.Event {
	t.Helper()
	rec, err := intent2.ParseRecord(recordFor(sk, iid, now, exp, ""))
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Validate(int64(now)); err != nil {
		t.Fatal(err)
	}
	body := CardBody(rec)
	body["via"] = "agent"
	raw, _ := json.Marshal(body)
	ev, err := BuildCard(sk.Hex(), iid, raw, "meal", exp, now)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// recordFor is a valid meal record of sk, approved at now, expiring at exp.
func recordFor(sk nostr.SecretKey, iid string, now nostr.Timestamp, exp int64, extra string) []byte {
	return []byte(`{"v":1,"iid":"` + iid + `","category":"meal","pv":1,"principal":{"key":"` + sk.Public().Hex() +
		`","adult":true},"agent":{"name":"t","ver":"1"},"summary":"hotpot","approved_at":` + itoa(int64(now)) +
		`,"window":{"from":` + itoa(int64(now)+7200) + `,"to":` + itoa(int64(now)+18000) + `},"area":"徐汇"` +
		`,"party":{"min":3,"max":4},"expires_at":` + itoa(exp) + `,"prov":{"party":"said","window":"said","area":"said"},` +
		`"offer":{"cuisine":{"val":["hotpot"],"tier":"public","src":"said"},"diet":{"val":["no_spicy"],"tier":"match_only","reveal":"r0","src":"said"}},` +
		`"need":[],"pref":[],"mandate":{"auto":"disclose","peers":5,"proposals":3}` + extra + `}`)
}

func assertPerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		t.Fatalf("%s perm %o, want %o", path, info.Mode().Perm(), want)
	}
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// TestConcurrentSaveRecordKeepsAll runs writers in parallel: without the lock
// around read-modify-write, later writers overwrite earlier records.
func TestConcurrentSaveRecordKeepsAll(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	const n = 16
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		// Cards are built here: t.Fatal must not run on a worker goroutine.
		iid := strings.Repeat(string("0123456789abcdef"[i]), 32)
		raw, _ := json.Marshal(mustCard(t, alice, iid, 1_700_000_000))
		go func() { errs <- SaveRecord(alice, recJSON(alice, iid, ""), raw) }()
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ListRecords(alice); err != nil || len(got) != n {
		t.Fatalf("records after concurrent saves: %d, %v", len(got), err)
	}
}

// TestStateRejectsUnknownFields: a field this binary does not know would be
// silently dropped by its next write, so reading fails instead.
func TestStateRejectsUnknownFields(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	var loc stateLoc
	if err := withState(alice, func(l stateLoc, _ *identityState) error { loc = l; return nil }); err != nil {
		t.Fatal(err)
	}
	gcm, err := stateCipher(loc.key)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	sealed := gcm.Seal(nonce, nonce, []byte(`{"records":{},"future":1}`), loc.aad)
	if err := os.WriteFile(filepath.Join(loc.dir, stateFile), sealed, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err == nil {
		t.Fatal("state with an unknown field read")
	}
}

func recJSON(sk nostr.SecretKey, iid, extra string) []byte {
	return recordFor(sk, iid, 1_700_000_000, 1_700_003_600, extra)
}

func TestLegacyPlaintextStateRefused(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err == nil {
		t.Fatal("plaintext state.json ignored")
	}
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err != nil {
		t.Fatal(err)
	}
	hexDir := filepath.Join(home, identity.KeyStoreDirName, "intent", alice.Public().Hex())
	if err := os.MkdirAll(hexDir, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err != nil {
		t.Fatalf("empty directory of the earlier layout refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hexDir, "state.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err == nil || !strings.Contains(err.Error(), "move it") {
		t.Fatalf("plaintext state of the earlier layout: %v", err)
	}
}

// TestSaveRecordChecksProjection: a card carrying more than the record's
// public projection, or a record that does not validate, is not stored.
func TestSaveRecordChecksProjection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	now := nostr.Timestamp(1_700_000_000)
	exp := int64(now) + 3600
	rec := recordFor(alice, iid, now, exp, "")
	r, err := intent2.ParseRecord(rec)
	if err != nil {
		t.Fatal(err)
	}
	body := CardBody(r)
	body["via"] = "agent"
	body["offer"] = map[string]any{"cuisine": []any{"hotpot"}, "diet": []any{"no_spicy"}} // diet is match_only
	raw, _ := json.Marshal(body)
	leaky, err := BuildCard(alice.Hex(), iid, raw, "meal", exp, now)
	if err != nil {
		t.Fatal(err)
	}
	leakyRaw, _ := json.Marshal(leaky)
	if err := SaveRecord(alice, rec, leakyRaw); err == nil {
		t.Fatal("card with a match_only field saved")
	}
	good, _ := json.Marshal(mustCardExp(t, alice, iid, now, exp))
	if err := SaveRecord(alice, recordFor(alice, iid, now+10, exp, ""), good); err == nil {
		t.Fatal("record approved after the card was signed saved")
	}
	if err := SaveRecord(alice, rec, good); err != nil {
		t.Fatal(err)
	}
}

func TestStateFileMustBeRegular(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	savedCard(t, alice, strings.Repeat("ab", 16), 1_700_000_000, 1_700_003_600)
	target := filepath.Join(home, "elsewhere")
	if err := os.Rename(filepath.Join(dir, stateFile), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := ListRecords(alice); err == nil {
		t.Fatal("symlinked state file followed")
	}
}

// savedCard publishes and saves alice's record, so sessions on it have a record.
func savedCard(t *testing.T, sk nostr.SecretKey, iid string, now nostr.Timestamp, exp int64) *nostr.Event {
	t.Helper()
	card := mustCardExp(t, sk, iid, now, exp)
	raw, _ := json.Marshal(card)
	if err := SaveRecord(sk, recordFor(sk, iid, now, exp, ""), raw); err != nil {
		t.Fatal(err)
	}
	return card
}

// putRecord stores a responder's record, which has no card of its own.
func putRecord(t *testing.T, sk nostr.SecretKey, iid string) {
	t.Helper()
	err := update(sk, func(st *identityState) error {
		st.Records[iid] = recordDisk{Record: recordFor(sk, iid, 1_700_000_000, 1_700_003_600, "")}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestReserveIIDBlocksSecondPublisher(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	now := nostr.Timestamp(1_700_000_000)
	rec := recordFor(alice, iid, now, int64(now)+3600, "")
	if err := ReserveIID(alice, rec, 0); err == nil {
		t.Fatal("reservation at time 0 taken")
	}
	if err := ReserveIID(alice, recordFor(alice, iid, now, int64(now)-1, ""), int64(now)); err == nil {
		t.Fatal("record that does not validate reserved")
	}
	if err := ReserveIID(alice, rec, int64(now)); err != nil {
		t.Fatal(err)
	}
	if err := ReserveIID(alice, rec, int64(now)+1); err == nil {
		t.Fatal("second publisher reserved the same iid")
	}
	card, _ := json.Marshal(mustCardExp(t, alice, iid, now, int64(now)+3600))
	if err := SaveRecord(alice, rec, card); err != nil {
		t.Fatalf("filling the reservation: %v", err)
	}
	if err := ReserveIID(alice, rec, int64(now)+reserveTTL+1); err == nil {
		t.Fatal("published iid reserved again")
	}
	other := strings.Repeat("cd", 16)
	stale := recordFor(alice, other, now, int64(now)+3600, "")
	if err := ReserveIID(alice, stale, int64(now)); err != nil {
		t.Fatal(err)
	}
	if err := ReserveIID(alice, stale, int64(now)+reserveTTL); err != nil {
		t.Fatalf("crashed publisher's reservation not released: %v", err)
	}
}

// ---- SaveRecordOnly (PR #420) ----

func TestSaveRecordOnly(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	now := int64(1_700_000_000)
	rec := recJSON(alice, iid, "")
	if err := SaveRecordOnly(alice, rec, now); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecordOnly(alice, rec, now); err != nil {
		t.Fatalf("same record again: %v", err)
	}
	var indented bytes.Buffer
	_ = json.Indent(&indented, rec, "", "  ")
	if err := SaveRecordOnly(alice, indented.Bytes(), now); err != nil {
		t.Fatalf("same record, other spacing: %v", err)
	}
	if err := SaveRecordOnly(alice, recJSON(alice, iid, `,"goal":"other"`), now); err == nil {
		t.Fatal("another record took a used iid")
	}
	if err := SaveRecordOnly(nostr.Generate(), rec, now); err == nil {
		t.Fatal("record of another principal saved")
	}
	if err := SaveRecordOnly(alice, recJSON(alice, strings.Repeat("ee", 16), ""), now+7200); err == nil {
		t.Fatal("record that does not validate at now saved (expired)")
	}
	reserved := recJSON(alice, strings.Repeat("cd", 16), "")
	if err := ReserveIID(alice, reserved, now); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecordOnly(alice, reserved, now); err == nil {
		t.Fatal("reserved iid taken as a record-only entry")
	}
	pub := strings.Repeat("ef", 16)
	card, _ := json.Marshal(mustCard(t, alice, pub, 1_700_000_000))
	pubRec := recJSON(alice, pub, "")
	if err := SaveRecord(alice, pubRec, card); err != nil {
		t.Fatal(err)
	}
	if err := SaveRecordOnly(alice, pubRec, now); err == nil {
		t.Fatal("published iid taken as a record-only entry")
	}
}
