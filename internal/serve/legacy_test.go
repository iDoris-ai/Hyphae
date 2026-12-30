package serve

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
)

// legacyDir writes an old data directory holding bob and dave (encrypted
// with password, or plaintext when it is "") and contact carol, plus any
// extra identities, then points dataroot back at the serve directory.
func legacyDir(t *testing.T, password string, extra map[string]nostr.SecretKey) string {
	t.Helper()
	prev, _ := dataroot.Dir()
	old := filepath.Join(t.TempDir(), ".hyphae")
	if err := dataroot.Set(old); err != nil {
		t.Fatal(err)
	}
	defer dataroot.Set(prev)
	ks, _ := identity.LoadKeyStore()
	for _, n := range []string{"bob", "dave"} {
		if _, err := identity.CreateIdentityWithPassword(ks, n, password); err != nil {
			t.Fatal(err)
		}
	}
	for n, sk := range extra {
		if _, err := identity.ImportIdentityWithPassword(ks, n, password, sk, false); err != nil {
			t.Fatal(err)
		}
	}
	if err := identity.AddContact(ks, "carol", common.EncodeNpub(nostr.Generate().Public())); err != nil {
		t.Fatal(err)
	}
	return old
}

// snapshot lists every path under dir with its mode and content hash.
func snapshot(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		fi, _ := os.Lstat(p)
		data, _ := os.ReadFile(p)
		fmt.Fprintf(&b, "%s %v %d %x\n", p, fi.Mode(), fi.ModTime().UnixNano(), sha256.Sum256(data))
		return nil
	})
	return b.String()
}

const legacyPath = "/v1/identities/import-legacy"

func importLegacy(t *testing.T, h *handler, body string) (int, string) {
	t.Helper()
	return call(t, h, "POST", legacyPath, "application/json", "", body)
}

func TestImportLegacyMerges(t *testing.T) {
	h, v := unlockedHandler(t)
	old := legacyDir(t, "oldpw", nil)
	if err := os.WriteFile(filepath.Join(old, "daemon.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := snapshot(t, old)

	code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":"oldpw"}`, old+"/"))
	if code != 200 || out != `{"ok":true,"data":{"identities":["bob","dave"],"skipped_identities":[],"contacts":["carol"],"skipped_contacts":[]}}` {
		t.Fatalf("%d %s", code, out)
	}
	// The keys are re-encrypted under the serve password and restore the old ones.
	ks, _ := identity.LoadKeyStore()
	if err := identity.UnlockKeyStore(ks, "pw"); err != nil || ks.DefaultIdentity != "alice" || ks.Contacts["carol"] == nil {
		t.Fatalf("%v %+v", err, ks)
	}
	prev, _ := dataroot.Dir()
	_ = dataroot.Set(old)
	oks, _ := identity.LoadKeyStore()
	_ = identity.UnlockKeyStore(oks, "oldpw")
	_ = dataroot.Set(prev)
	for _, n := range []string{"bob", "dave"} {
		_, got, err1 := identity.ExportKey(ks, n)
		_, wantKey, err2 := identity.ExportKey(oks, n)
		if err1 != nil || err2 != nil || got != wantKey || ks.Identities[n].Nsec == got {
			t.Fatalf("%s: key not carried over encrypted (%v %v)", n, err1, err2)
		}
	}
	if st := v.status.Load(); st.locked {
		t.Fatal("vault locked after merge")
	}

	// A second run skips everything; the old directory was never written.
	code, out = importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":"oldpw"}`, old))
	if code != 200 || !strings.Contains(out, `"identities":[],"skipped_identities":["bob","dave"],"contacts":[],"skipped_contacts":["carol"]`) {
		t.Fatalf("%d %s", code, out)
	}
	if snapshot(t, old) != before {
		t.Fatal("the old directory changed")
	}
}

func TestImportLegacyPlaintextAndSameKey(t *testing.T) {
	h, _ := unlockedHandler(t)
	ks, _ := identity.LoadKeyStore()
	_ = identity.UnlockKeyStore(ks, "pw")
	alice, _ := identity.GetSecretKey(ks, "alice")
	old := legacyDir(t, "", map[string]nostr.SecretKey{"alias": alice})
	code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q}`, old))
	if code != 200 || !strings.Contains(out, `"identities":["bob","dave"],"skipped_identities":["alias"]`) {
		t.Fatalf("%d %s", code, out)
	}
}

func TestImportLegacyConflictWritesNothing(t *testing.T) {
	h, _ := unlockedHandler(t)
	old := legacyDir(t, "oldpw", map[string]nostr.SecretKey{"alice": nostr.Generate()})
	code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":"oldpw"}`, old))
	if code != 409 || !strings.Contains(out, `"error":"nickname_exists"`) {
		t.Fatalf("%d %s", code, out)
	}
	if ks, _ := identity.LoadKeyStore(); len(ks.Identities) != 1 {
		t.Fatal("a failed merge wrote")
	}
}

func TestImportLegacyRefuses(t *testing.T) {
	h, _ := unlockedHandler(t)
	data, _ := dataroot.Dir()
	old := legacyDir(t, "oldpw", nil)
	link := filepath.Join(t.TempDir(), "link")
	_ = os.Symlink(old, link)
	empty := t.TempDir()
	ksLink := t.TempDir()
	_ = os.Symlink(filepath.Join(old, "keystore.json"), filepath.Join(ksLink, "keystore.json"))
	inner := t.TempDir() // a symlink that stays inside from
	raw, _ := os.ReadFile(filepath.Join(old, "keystore.json"))
	_ = os.WriteFile(filepath.Join(inner, "real.json"), raw, 0o600)
	_ = os.Symlink("real.json", filepath.Join(inner, "keystore.json"))
	fifo := t.TempDir()
	_ = syscall.Mkfifo(filepath.Join(fifo, "keystore.json"), 0o600)
	body := func(from, extra string) string { return fmt.Sprintf(`{"from":%q%s}`, from, extra) }
	for _, c := range []struct {
		name, body string
		status     int
		want       string
	}{
		{"wrong password", body(old, `,"password":"nope"`), 403, `"bad_backup_password"`},
		{"missing password", body(old, ""), 403, `"bad_backup_password","message":"the old keystore is encrypted; send the password`},
		{"relative", body("rel/.hyphae", ""), 400, `"from must be an absolute path`},
		{"absent", body(filepath.Join(empty, "nope"), ""), 400, `"user_error"`},
		{"symlink", body(link, `,"password":"oldpw"`), 400, `not a symlink`},
		{"the data dir", body(data, ""), 400, `must not be, contain or lie inside`},
		{"above the data dir", body(filepath.Dir(data), ""), 400, `must not be, contain or lie inside`},
		{"no keystore", body(empty, ""), 400, `has no keystore.json`},
		{"symlinked keystore", body(ksLink, ""), 400, `not a regular file`},
		{"inner symlinked keystore", body(inner, `,"password":"oldpw"`), 400, `not a regular file`},
		{"fifo keystore", body(fifo, ""), 400, `not a regular file`},
		{"unknown field", body(old, `,"confirm":true`), 400, `"user_error"`},
	} {
		if code, out := importLegacy(t, h, c.body); code != c.status || !strings.Contains(out, c.want) {
			t.Errorf("%s: %d %s", c.name, code, out)
		}
	}

	// A running daemon on the old directory holds its daemon.lock.
	f, err := os.OpenFile(filepath.Join(old, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if code, out := importLegacy(t, h, body(old, `,"password":"oldpw"`)); code != 409 || !strings.Contains(out, `"write_conflict"`) {
		t.Fatalf("%d %s", code, out)
	}
}

func TestImportLegacyGates(t *testing.T) {
	runCases(t, []apiCase{
		{name: "wrong content type", method: "POST", path: legacyPath, ctype: "text/plain", body: `{}`, status: 415, want: `"user_error"`},
		{name: "no bearer", method: "POST", path: legacyPath, ctype: "application/json", auth: "-", body: `{}`, status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: legacyPath, status: 405, want: `"user_error"`},
	})
	h, v := unlockedHandler(t)
	old := legacyDir(t, "oldpw", nil)
	v.mu.Lock()
	v.ks, v.password = nil, ""
	v.mu.Unlock()
	if code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":"oldpw"}`, old)); code != 423 || !strings.Contains(out, `"keystore_locked"`) {
		t.Fatalf("%d %s", code, out)
	}
	// Locked is answered before the old directory is even looked at.
	if code, out := importLegacy(t, h, `{"from":"/nonexistent"}`); code != 423 {
		t.Fatalf("%d %s", code, out)
	}
}

// A keystore without a default takes the old one's; the old password may be
// as long as the CLI allows.
func TestImportLegacyAdoptsDefault(t *testing.T) {
	useDataDir(t)
	if _, err := identity.CreateEncryptedKeyStore("pw"); err != nil {
		t.Fatal(err)
	}
	kc := newFakeKeychain()
	kc.items["acct"] = "pw"
	v := newVault(kc, "acct")
	autoUnlock(v)
	h := newHandler(4321, "s3cret", "dev", v)
	long := strings.Repeat("p", 4096)
	old := legacyDir(t, long, nil)
	if code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":%q}`, old, long+"p")); code != 400 {
		t.Fatalf("4097-byte password: %d %s", code, out)
	}
	if code, out := importLegacy(t, h, fmt.Sprintf(`{"from":%q,"password":%q}`, old, long)); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	if ks, _ := identity.LoadKeyStore(); ks.DefaultIdentity != "bob" {
		t.Fatalf("default = %q", ks.DefaultIdentity)
	}
}
