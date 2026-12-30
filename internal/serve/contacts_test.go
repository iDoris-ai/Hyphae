package serve

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

var (
	bobPK   = nostr.Generate().Public()
	bobNpub = common.EncodeNpub(bobPK)
	eveNpub = common.EncodeNpub(nostr.Generate().Public())
)

// contactHandler is unlockedHandler plus contacts bob (human) and bobby
// (agent), both saved with bobNpub.
func contactHandler(t *testing.T) (*handler, *vault) {
	t.Helper()
	h, v := unlockedHandler(t)
	ks, err := identity.LoadKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	for nick, role := range map[string]types.Role{"bob": types.RoleHuman, "bobby": types.RoleAgent} {
		if err := identity.AddContactWithRole(ks, nick, bobNpub, role); err != nil {
			t.Fatal(err)
		}
	}
	return h, v
}

func runContactCases(t *testing.T, cases []apiCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, v := contactHandler(t)
			if c.locked {
				v.mu.Lock()
				v.ks, v.password = nil, ""
				v.mu.Unlock()
			}
			code, body := call(t, h, c.method, c.path, c.ctype, c.auth, c.body)
			if code != c.status || !strings.Contains(body, c.want) {
				t.Fatalf("%s %s = %d %s; want %d containing %s", c.method, c.path, code, body, c.status, c.want)
			}
		})
	}
}

// sortContacts re-encodes an envelope with its contact list sorted by nickname.
func sortContacts(t *testing.T, body string) string {
	t.Helper()
	var env struct {
		OK   bool                   `json:"ok"`
		Data []identity.ContactView `json:"data"`
	}
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	slices.SortFunc(env.Data, func(a, b identity.ContactView) int { return strings.Compare(a.Nickname, b.Nickname) })
	b, _ := json.Marshal(env)
	return string(b)
}

func TestContactListEndpoint(t *testing.T) {
	runContactCases(t, []apiCase{
		// The keystore is a map, so list order is not fixed (CLI too).
		{name: "ok", method: "GET", path: "/v1/contacts", status: 200, want: `{"nickname":"bob","npub":"` + bobNpub + `","role":"human"}`},
		{name: "readable while locked", method: "GET", path: "/v1/contacts", locked: true, status: 200, want: `"role":"agent"`},
		{name: "no bearer", method: "GET", path: "/v1/contacts", auth: "-", status: 401, want: `"auth_error"`},
		{name: "method", method: "PUT", path: "/v1/contacts", status: 405, want: `"user_error"`},
	})
	h, _ := contactHandler(t)
	ks, _ := identity.LoadKeyStore()
	if _, body := call(t, h, "GET", "/v1/contacts", "", "", ""); sortContacts(t, body) != sortContacts(t, cliData(t, identity.ContactViews(ks))) {
		t.Fatalf("shape differs from the CLI: %s", body)
	}
	h, _ = unlockedHandler(t)
	if _, body := call(t, h, "GET", "/v1/contacts", "", "", ""); body != `{"ok":true,"data":[]}` {
		t.Fatalf("empty list: %s", body)
	}
	for path, allow := range map[string]string{"/v1/contacts": "GET, POST", "/v1/contacts/bob": "DELETE, PATCH"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("PUT", path, nil)
		req.Host, req.Header["Authorization"] = "127.0.0.1:4321", []string{"Bearer s3cret"}
		h.ServeHTTP(rec, req)
		if rec.Code != 405 || rec.Header().Get("Allow") != allow {
			t.Fatalf("%s: %d Allow %q", path, rec.Code, rec.Header().Get("Allow"))
		}
	}
}

func TestContactAddEndpoint(t *testing.T) {
	const js = "application/json"
	add := func(fields string) string { return `{"nickname":"eve","npub":"` + eveNpub + `"` + fields + `}` }
	runContactCases(t, []apiCase{
		{name: "ok", method: "POST", path: "/v1/contacts", ctype: js, body: add(""), status: 200, want: `{"ok":true,"data":{"nickname":"eve","npub":"` + eveNpub + `","role":"human"}}`},
		{name: "agent", method: "POST", path: "/v1/contacts", ctype: js, body: add(`,"role":"agent"`), status: 200, want: `"role":"agent"`},
		{name: "hex key stored as npub", method: "POST", path: "/v1/contacts", ctype: js, body: `{"nickname":"eve","npub":"` + bobPK.Hex() + `"}`, status: 200, want: `"npub":"` + bobNpub + `"`},
		{name: "locked", method: "POST", path: "/v1/contacts", ctype: js, body: add(""), locked: true, status: 200, want: `"nickname":"eve"`},
		{name: "bad role", method: "POST", path: "/v1/contacts", ctype: js, body: add(`,"role":"robot"`), status: 400, want: `"error":"user_error","message":"invalid --role \"robot\": must be \"human\" or \"agent\""`},
		{name: "empty role", method: "POST", path: "/v1/contacts", ctype: js, body: add(`,"role":""`), status: 400, want: `invalid --role`},
		{name: "missing npub", method: "POST", path: "/v1/contacts", ctype: js, body: `{"nickname":"eve"}`, status: 400, want: `"message":"--nickname and --npub are required"`},
		{name: "missing nickname", method: "POST", path: "/v1/contacts", ctype: js, body: `{"npub":"` + eveNpub + `"}`, status: 400, want: `"--nickname and --npub are required"`},
		{name: "bad npub", method: "POST", path: "/v1/contacts", ctype: js, body: `{"nickname":"eve","npub":"npub1nope"}`, status: 400, want: `"message":"--npub must be a valid public key"`},
		// The CLI reports a duplicate add as other_error; serve answers 409
		// nickname_exists, like a rename onto a taken name.
		{name: "duplicate", method: "POST", path: "/v1/contacts", ctype: js, body: `{"nickname":"bob","npub":"` + eveNpub + `"}`, status: 409, want: `{"ok":false,"error":"nickname_exists","message":"contact 'bob' already exists"}`},
		{name: "unknown field", method: "POST", path: "/v1/contacts", ctype: js, body: add(`,"x":1`), status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "POST", path: "/v1/contacts", ctype: "text/plain", body: add(""), status: 415, want: `"user_error"`},
		{name: "no bearer", method: "POST", path: "/v1/contacts", ctype: js, auth: "-", body: add(""), status: 401, want: `"auth_error"`},
	})
	// The response is the CLI data for the stored contact.
	h, _ := contactHandler(t)
	_, body := call(t, h, "POST", "/v1/contacts", js, "", add(`,"role":"agent"`))
	ks, _ := identity.LoadKeyStore()
	if c := ks.Contacts["eve"]; c == nil || c.Role != types.RoleAgent || body != cliData(t, map[string]string{"nickname": "eve", "npub": eveNpub, "role": "agent"}) {
		t.Fatalf("%s / %+v", body, c)
	}
}

func TestContactRenameEndpoint(t *testing.T) {
	const js = "application/json"
	runContactCases(t, []apiCase{
		{name: "ok", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"robert"}`, status: 200, want: `{"ok":true,"data":{"nickname":"robert","npub":"` + bobNpub + `","old_nickname":"bob","role":"human"}}`},
		{name: "trimmed", method: "PATCH", path: "/v1/contacts/bobby", ctype: js, body: `{"nickname":"  bot  "}`, status: 200, want: `"nickname":"bot"`},
		{name: "escaped name", method: "PATCH", path: "/v1/contacts/b%6Fb", ctype: js, body: `{"nickname":"robert"}`, status: 200, want: `"old_nickname":"bob"`},
		{name: "same name", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"bob"}`, status: 200, want: `"old_nickname":"bob"`},
		{name: "locked", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"robert"}`, locked: true, status: 200, want: `"nickname":"robert"`},
		{name: "ambiguous npub", method: "PATCH", path: "/v1/contacts/" + bobNpub, ctype: js, body: `{"nickname":"robert"}`, status: 400, want: `"error":"user_error","message":"npub is saved under several nicknames; give the nickname"`},
		{name: "not found", method: "PATCH", path: "/v1/contacts/zed", ctype: js, body: `{"nickname":"robert"}`, status: 400, want: `"message":"contact not found"`},
		{name: "taken", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"bobby"}`, status: 409, want: `"error":"nickname_exists"`},
		{name: "blank nickname", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"   "}`, status: 400, want: `"nickname is required"`},
		{name: "unknown field", method: "PATCH", path: "/v1/contacts/bob", ctype: js, body: `{"nickname":"r","role":"agent"}`, status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "PATCH", path: "/v1/contacts/bob", body: `{"nickname":"r"}`, status: 415, want: `"user_error"`},
		{name: "no bearer", method: "PATCH", path: "/v1/contacts/bob", ctype: js, auth: "-", body: `{"nickname":"r"}`, status: 401, want: `"auth_error"`},
		{name: "no name", method: "PATCH", path: "/v1/contacts/", ctype: js, body: `{"nickname":"r"}`, status: 404, want: `"user_error"`},
	})
}

func TestContactRemoveEndpoint(t *testing.T) {
	runContactCases(t, []apiCase{
		{name: "ok", method: "DELETE", path: "/v1/contacts/bob", status: 200, want: `{"ok":true,"data":{"npub":"` + bobNpub + `","removed":["bob"]}}`},
		{name: "by npub removes all", method: "DELETE", path: "/v1/contacts/" + bobNpub, status: 200, want: `"removed":["bob","bobby"]`},
		{name: "locked", method: "DELETE", path: "/v1/contacts/bob", locked: true, status: 200, want: `"removed":["bob"]`},
		{name: "not found", method: "DELETE", path: "/v1/contacts/zed", status: 400, want: `"error":"user_error","message":"contact not found"`},
		{name: "no bearer", method: "DELETE", path: "/v1/contacts/bob", auth: "-", status: 401, want: `"auth_error"`},
		{name: "nested path", method: "DELETE", path: "/v1/contacts/bob/x", status: 404, want: `"user_error"`},
	})
	h, _ := contactHandler(t)
	call(t, h, "DELETE", "/v1/contacts/bob", "", "", "")
	if ks, _ := identity.LoadKeyStore(); ks.Contacts["bob"] != nil || ks.Contacts["bobby"] == nil {
		t.Fatalf("contacts after remove: %v", ks.Contacts)
	}
}

// With no keystore on disk (auto-unlock failed), contact writes do not create
// a plaintext one; reads answer an empty list like the CLI.
func TestContactWritesNeedAKeystore(t *testing.T) {
	useDataDir(t)
	h := newHandler(4321, "s3cret", "dev", newVault(newFakeKeychain(), "acct"))
	code, body := call(t, h, "POST", "/v1/contacts", "application/json", "", `{"nickname":"eve","npub":"`+eveNpub+`"}`)
	if code != 423 || !strings.Contains(body, `"keystore_locked"`) {
		t.Fatalf("%d %s", code, body)
	}
	if ks, _ := identity.LoadKeyStore(); ks.StoreExists {
		t.Fatal("a keystore was written")
	}
	if code, body := call(t, h, "GET", "/v1/contacts", "", "", ""); code != 200 || body != `{"ok":true,"data":[]}` {
		t.Fatalf("%d %s", code, body)
	}
}

// Parallel serve writes and CLI writers (the same transaction functions) all
// land; the keystore flock orders them.
func TestConcurrentContactWrites(t *testing.T) {
	h, _ := contactHandler(t)
	const n = 8
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(3)
		go func() {
			defer wg.Done()
			npub := common.EncodeNpub(nostr.Generate().Public())
			if code, body := call(t, h, "POST", "/v1/contacts", "application/json", "", fmt.Sprintf(`{"nickname":"s%d","npub":%q}`, i, npub)); code != 200 {
				t.Error(body)
			}
		}()
		go func() { // what `hyphae contact add` does
			defer wg.Done()
			ks, err := identity.LoadKeyStore()
			if err == nil {
				_, err = identity.AddContactData(ks, fmt.Sprintf("c%d", i), common.EncodeNpub(nostr.Generate().Public()), types.RoleHuman)
			}
			if err != nil {
				t.Error(err)
			}
		}()
		go func() {
			defer wg.Done()
			if code, body := call(t, h, "GET", "/v1/contacts", "", "", ""); code != 200 {
				t.Error(body)
			}
		}()
	}
	wg.Wait()
	_, body := call(t, h, "GET", "/v1/contacts", "", "", "")
	var got struct{ Data []identity.ContactView }
	if err := json.Unmarshal([]byte(body), &got); err != nil || len(got.Data) != 2*n+2 {
		t.Fatalf("contacts %d (%v): %s", len(got.Data), err, body)
	}
	// Renames racing on one contact: exactly one wins, the rest are not found.
	ok := make(chan int, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, _ := call(t, h, "PATCH", "/v1/contacts/s0", "application/json", "", fmt.Sprintf(`{"nickname":"r%d"}`, i))
			ok <- code
		}()
	}
	wg.Wait()
	close(ok)
	wins := 0
	for code := range ok {
		if code == 200 {
			wins++
		} else if code != 400 {
			t.Errorf("rename status %d", code)
		}
	}
	if wins != 1 {
		t.Fatalf("%d renames won", wins)
	}
}

// A contact write while locked keeps the identities encrypted: the keystore
// still unlocks with its password and alice's key still decrypts.
func TestLockedContactWriteKeepsKeystoreEncrypted(t *testing.T) {
	h, v := contactHandler(t)
	v.mu.Lock()
	v.ks, v.password = nil, ""
	v.mu.Unlock()
	for _, req := range [][3]string{
		{"POST", "/v1/contacts", `{"nickname":"eve","npub":"` + eveNpub + `"}`},
		{"PATCH", "/v1/contacts/eve", `{"nickname":"eva"}`},
		{"DELETE", "/v1/contacts/bob", ""},
		{"POST", "/v1/identities/default", `{"nickname":"alice"}`},
	} {
		if code, body := call(t, h, req[0], req[1], "application/json", "", req[2]); code != 200 {
			t.Fatalf("%s %s: %d %s", req[0], req[1], code, body)
		}
	}
	ks, err := identity.LoadKeyStore()
	if err != nil || !ks.Encrypted {
		t.Fatalf("encrypted %v, err %v", ks != nil && ks.Encrypted, err)
	}
	if err := identity.UnlockKeyStore(ks, "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.GetSecretKey(ks, "alice"); err != nil {
		t.Fatalf("alice not decryptable: %v", err)
	}
}

// A keystore removed under an unlocked serve: a contact write answers 423,
// locks the vault (so /v1/unlock is not stuck at 409) and writes nothing.
func TestContactWriteAfterKeystoreRemovedLocks(t *testing.T) {
	h, _ := contactHandler(t)
	dir, _ := dataroot.Dir()
	if err := os.Remove(filepath.Join(dir, identity.KeyStoreFile)); err != nil {
		t.Fatal(err)
	}
	for _, req := range [][3]string{
		{"POST", "/v1/contacts", `{"nickname":"eve","npub":"` + eveNpub + `"}`},
		{"POST", "/v1/identities/default", `{"nickname":"alice"}`},
	} {
		if code, body := call(t, h, req[0], req[1], "application/json", "", req[2]); code != 423 || !strings.Contains(body, `"keystore_locked"`) {
			t.Fatalf("%s %s: %d %s", req[0], req[1], code, body)
		}
	}
	if got := health(t, h); got != `"locked":true,"identity":null` {
		t.Fatalf("/health: %s", got)
	}
	if rec, body := post(t, h, `{"password":"pw"}`); rec.Code == 409 {
		t.Fatalf("unlock still says unlocked: %s", body)
	}
	if _, err := os.Stat(filepath.Join(dir, identity.KeyStoreFile)); !os.IsNotExist(err) {
		t.Fatalf("keystore recreated: %v", err)
	}
}

// A nickname with "/" (the CLI allows it) is addressed percent-encoded.
func TestContactNameWithSlash(t *testing.T) {
	h, _ := contactHandler(t)
	if code, body := call(t, h, "POST", "/v1/contacts", "application/json", "", `{"nickname":"a/b","npub":"`+eveNpub+`"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if code, body := call(t, h, "DELETE", "/v1/contacts/a%2Fb", "", "", ""); code != 200 || !strings.Contains(body, `"removed":["a/b"]`) {
		t.Fatalf("%d %s", code, body)
	}
}

// The same for a keystore without a password: the empty on-disk state must
// not pass as "still unlocked", or a later create would write a new file.
func TestPlaintextKeystoreRemovedLocks(t *testing.T) {
	dir := useDataDir(t)
	ks, _ := identity.LoadKeyStore()
	if _, err := identity.CreateIdentityWithPassword(ks, "alice", ""); err != nil {
		t.Fatal(err)
	}
	v := newVault(newFakeKeychain(), "acct")
	autoUnlock(v)
	h := newHandler(4321, "s3cret", "dev", v)
	if err := os.Remove(filepath.Join(dir, identity.KeyStoreFile)); err != nil {
		t.Fatal(err)
	}
	if code, body := call(t, h, "POST", "/v1/contacts", "application/json", "", `{"nickname":"eve","npub":"`+eveNpub+`"}`); code != 423 {
		t.Fatalf("%d %s", code, body)
	}
	if got := health(t, h); got != `"locked":true,"identity":null` {
		t.Fatalf("/health: %s", got)
	}
	if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob"}`); code != 423 {
		t.Fatalf("%d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(dir, identity.KeyStoreFile)); !os.IsNotExist(err) {
		t.Fatalf("keystore recreated: %v", err)
	}
}
