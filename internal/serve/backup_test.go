package serve

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
)

// backup returns a fresh key's npub and its ncryptsec under pass.
func backup(t *testing.T, pass string) (npub, ncryptsec string) {
	t.Helper()
	sk := nostr.Generate()
	ncryptsec, err := identity.EncryptBackup(common.EncodeNsec(sk), pass)
	if err != nil {
		t.Fatal(err)
	}
	return common.EncodeNpub(sk.Public()), ncryptsec
}

func TestIdentityImportEndpoint(t *testing.T) {
	const js, p = "application/json", "/v1/identities/import"
	npub, enc := backup(t, "backup-pw")
	body := func(extra string) string {
		return fmt.Sprintf(`{"nickname":"bob","ncryptsec":%q,"backup_password":"backup-pw"%s}`, enc, extra)
	}
	runCases(t, []apiCase{
		{name: "ok", method: "POST", path: p, ctype: js, body: body(""), status: 200, want: fmt.Sprintf(`{"ok":true,"data":{"nickname":"bob","npub":%q}}`, npub)},
		{name: "wrong backup password", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"backup-pw"`, `"nope"`, 1), status: 401, want: `"error":"bad_backup_password"`},
		{name: "not an ncryptsec", method: "POST", path: p, ctype: js, body: `{"nickname":"bob","ncryptsec":"ncryptsec1xyz","backup_password":"x"}`, status: 400, want: `"error":"invalid_key"`},
		{name: "nickname exists", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"bob"`, `"alice"`, 1), status: 409, want: `"error":"nickname_exists"`},
		{name: "missing nickname", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"bob"`, `""`, 1), status: 400, want: `"nickname is required"`},
		{name: "control char nickname", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"bob"`, `"b\nob"`, 1), status: 400, want: `control characters"`},
		{name: "missing backup password", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"backup-pw"`, `""`, 1), status: 400, want: `"backup_password must be`},
		{name: "backup password with newline", method: "POST", path: p, ctype: js, body: strings.Replace(body(""), `"backup-pw"`, `"a\nb"`, 1), status: 400, want: `"backup_password must be`},
		{name: "unknown field", method: "POST", path: p, ctype: js, body: body(`,"password":"x"`), status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "POST", path: p, ctype: "text/plain", body: body(""), status: 415, want: `"user_error"`},
		{name: "locked", method: "POST", path: p, ctype: js, body: body(""), locked: true, status: 423, want: `"keystore_locked"`},
		{name: "no bearer", method: "POST", path: p, ctype: js, auth: "-", body: body(""), status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: p, status: 405, want: `"user_error"`},
	})

	h, _ := unlockedHandler(t)
	if code, out := call(t, h, "POST", p, js, "", body(`,"default":true`)); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	ks, _ := identity.LoadKeyStore()
	if ks.DefaultIdentity != "bob" || !ks.Encrypted || ks.Identities["bob"].Npub != npub || strings.HasPrefix(ks.Identities["bob"].Nsec, "nsec1") {
		t.Fatalf("keystore after import: default=%q %+v", ks.DefaultIdentity, ks.Identities["bob"])
	}
	// The same key again under another nickname.
	if code, out := call(t, h, "POST", p, js, "", strings.Replace(body(""), `"bob"`, `"bob2"`, 1)); code != 409 || !strings.Contains(out, `"npub_exists"`) {
		t.Fatalf("%d %s", code, out)
	}
}

func TestIdentityExportEndpoint(t *testing.T) {
	const js = "application/json"
	runCases(t, []apiCase{
		{name: "ok", method: "POST", path: "/v1/identities/alice/export", ctype: js, body: `{"backup_password":"backup-pw"}`, status: 200, want: `"nickname":"alice","npub":"npub1`},
		// The CLI answers an unknown nickname with other_error; serve keeps the code.
		{name: "unknown", method: "POST", path: "/v1/identities/zed/export", ctype: js, body: `{"backup_password":"backup-pw"}`, status: 500, want: `"error":"other_error","message":"identity 'zed' not found"`},
		{name: "missing backup password", method: "POST", path: "/v1/identities/alice/export", ctype: js, body: `{}`, status: 400, want: `"backup_password must be`},
		{name: "keystore password refused", method: "POST", path: "/v1/identities/alice/export", ctype: js, body: `{"backup_password":"x","password":"pw"}`, status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "POST", path: "/v1/identities/alice/export", ctype: "text/plain", body: `{"backup_password":"x"}`, status: 415, want: `"user_error"`},
		{name: "locked", method: "POST", path: "/v1/identities/alice/export", ctype: js, body: `{"backup_password":"x"}`, locked: true, status: 423, want: `"keystore_locked"`},
		{name: "no bearer", method: "POST", path: "/v1/identities/alice/export", ctype: js, auth: "-", body: `{"backup_password":"x"}`, status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: "/v1/identities/alice/export", status: 405, want: `"user_error"`},
	})

	h, _ := unlockedHandler(t)
	code, out := call(t, h, "POST", "/v1/identities/alice/export", js, "", `{"backup_password":"backup-pw"}`)
	var env struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil || code != 200 || len(env.Data) != 3 {
		t.Fatalf("%d %s", code, out)
	}
	ks, _ := identity.LoadKeyStore()
	sk, err := identity.DecryptNcryptsec(env.Data["ncryptsec"], "backup-pw")
	if err != nil || common.EncodeNpub(sk.Public()) != ks.Identities["alice"].Npub || env.Data["npub"] != ks.Identities["alice"].Npub {
		t.Fatalf("backup does not restore alice: %v %s", err, out)
	}
}

// Concurrent imports and exports all succeed and every import lands.
func TestBackupEndpointsConcurrent(t *testing.T) {
	// The eight requests queue for the one scrypt slot; on a slow CI runner
	// the last can wait past the 10 s kdfWait. The test is about every request
	// landing, not about the wait limit (TestBackupKDFBusyAndPasswordLimit).
	defer func(d time.Duration) { kdfWait = d }(kdfWait)
	kdfWait = 5 * time.Minute
	h, _ := unlockedHandler(t)
	var wg sync.WaitGroup
	errs := make(chan string, 8)
	for i := range 4 {
		_, enc := backup(t, "pw")
		wg.Add(2)
		go func() {
			defer wg.Done()
			b := fmt.Sprintf(`{"nickname":"n%d","ncryptsec":%q,"backup_password":"pw"}`, i, enc)
			if code, out := call(t, h, "POST", "/v1/identities/import", "application/json", "", b); code != 200 {
				errs <- out
			}
		}()
		go func() {
			defer wg.Done()
			if code, out := call(t, h, "POST", "/v1/identities/alice/export", "application/json", "", `{"backup_password":"pw"}`); code != 200 {
				errs <- out
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	if ks, _ := identity.LoadKeyStore(); len(ks.Identities) != 5 {
		t.Fatalf("identities = %d", len(ks.Identities))
	}
}

// A request that cannot get the scrypt slot in time answers 503 and changes
// nothing; a 4096-byte passphrase (the CLI limit) is accepted.
func TestBackupKDFBusyAndPasswordLimit(t *testing.T) {
	h, _ := unlockedHandler(t)
	long := strings.Repeat("p", 4096)
	if code, out := call(t, h, "POST", "/v1/identities/alice/export", "application/json", "", `{"backup_password":"`+long+`"}`); code != 200 {
		t.Fatalf("%d %s", code, out)
	}
	if code, _ := call(t, h, "POST", "/v1/identities/alice/export", "application/json", "", `{"backup_password":"`+long+`p"}`); code != 400 {
		t.Fatalf("4097 bytes: %d", code)
	}
	defer func(d time.Duration) { kdfWait = d }(kdfWait)
	kdfWait = 50 * time.Millisecond
	kdfSlot <- struct{}{}
	defer func() { <-kdfSlot }()
	_, enc := backup(t, "pw")
	b := fmt.Sprintf(`{"nickname":"bob","ncryptsec":%q,"backup_password":"pw"}`, enc)
	if code, out := call(t, h, "POST", "/v1/identities/import", "application/json", "", b); code != 503 || !strings.Contains(out, "busy") {
		t.Fatalf("%d %s", code, out)
	}
	if ks, _ := identity.LoadKeyStore(); len(ks.Identities) != 1 {
		t.Fatal("a refused import wrote")
	}
}
