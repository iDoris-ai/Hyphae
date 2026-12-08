package intentcli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

func TestStoreRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	me := alice.Public().Hex()
	now := nostr.Timestamp(1_700_000_000)
	iid := strings.Repeat("ab", 16)
	card := mustCard(t, alice, iid, now)
	rec := []byte(`{"iid":"` + iid + `","v":1}`)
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
	again := mustCard(t, alice, iid, now+1)
	rawAgain, _ := json.Marshal(again)
	if err := SaveRecord(me, rec, rawAgain); err != nil {
		t.Fatal(err)
	}
	if _, err := LookupIID(me, card.ID.Hex()); err == nil {
		t.Fatal("old event id still indexed")
	}
	if id, err := LookupIID(me, again.ID.Hex()); err != nil || id != iid {
		t.Fatalf("new event lookup %s %v", id, err)
	}

	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", me)
	assertPerm(t, dir, 0700)
	assertPerm(t, filepath.Join(dir, "state.json"), 0600)
	assertPerm(t, filepath.Join(dir, "lock"), 0600)
}

func TestBadIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := SaveRecord("nope", []byte(`{"iid":"`+strings.Repeat("a", 32)+`"}`), []byte(`{}`)); err == nil {
		t.Fatal("bad identity accepted")
	}
}

func mustCard(t *testing.T, sk nostr.SecretKey, iid string, now nostr.Timestamp) *nostr.Event {
	t.Helper()
	body := []byte(`{"v":2,"type":"intent","category":"meal","pv":1,"summary":"hotpot","expires_at":` + itoa(int64(now)+3600) + `,"via":"agent"}`)
	ev, err := BuildCard(sk.Hex(), iid, body, "meal", int64(now)+3600, now)
	if err != nil {
		t.Fatal(err)
	}
	return ev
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
	me := alice.Public().Hex()
	const n = 16
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			iid := strings.Repeat(string("0123456789abcdef"[i]), 32)
			card := mustCard(t, alice, iid, nostr.Timestamp(1_700_000_000+i))
			raw, _ := json.Marshal(card)
			errs <- SaveRecord(me, []byte(`{"iid":"`+iid+`","v":1}`), raw)
		}(i)
	}
	for i := 0; i < n; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got, err := ListRecords(me); err != nil || len(got) != n {
		t.Fatalf("records after concurrent saves: %d, %v", len(got), err)
	}
}
