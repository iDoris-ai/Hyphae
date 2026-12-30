package serve

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
)

// unlockedHandler seeds an encrypted keystore holding alice, unlocks it from
// the fake keychain and returns a handler that requires the secret s3cret.
func unlockedHandler(t *testing.T) (*handler, *vault) {
	t.Helper()
	useDataDir(t)
	seedKeystore(t, "pw")
	kc := newFakeKeychain()
	kc.items["acct"] = "pw"
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks == nil {
		t.Fatalf("not unlocked: %s", v.reason)
	}
	return newHandler(4321, "s3cret", "dev", v), v
}

type apiCase struct {
	name, method, path, ctype, auth, body string
	locked                                bool
	status                                int
	want                                  string // substring of the response body
}

// call sends one request; auth "" means the right bearer token, "-" none.
func call(t *testing.T, h *handler, method, path, ctype, auth, body string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = "127.0.0.1:4321"
	switch auth {
	case "":
		req.Header.Set("Authorization", "Bearer s3cret")
	case "-":
	default:
		req.Header.Set("Authorization", auth)
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func runCases(t *testing.T, cases []apiCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h, v := unlockedHandler(t)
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

// cliData is the data the CLI prints with --json for the same state: the
// shared function's result through the same envelope type.
func cliData(t *testing.T, data any) string {
	t.Helper()
	b, err := json.Marshal(common.Result{OK: true, Data: data})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIdentityListEndpoint(t *testing.T) {
	runCases(t, []apiCase{
		{name: "ok", method: "GET", path: "/v1/identities", status: 200, want: `{"ok":true,"data":[{"nickname":"alice","npub":"npub1`},
		{name: "readable while locked", method: "GET", path: "/v1/identities", locked: true, status: 200, want: `"nickname":"alice"`},
		{name: "no bearer", method: "GET", path: "/v1/identities", auth: "-", status: 401, want: `"auth_error"`},
		{name: "wrong bearer", method: "GET", path: "/v1/identities", auth: "Bearer nope", status: 401, want: `"auth_error"`},
		{name: "method", method: "DELETE", path: "/v1/identities", status: 405, want: `"user_error"`},
		{name: "unknown path", method: "GET", path: "/v1/identities/x", status: 404, want: `"user_error"`},
	})
	h, _ := unlockedHandler(t)
	ks, _ := identity.LoadKeyStore()
	if _, body := call(t, h, "GET", "/v1/identities", "", "", ""); body != cliData(t, identity.IdentityViews(ks)) {
		t.Fatalf("shape differs from the CLI: %s", body)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("PUT", "/v1/identities", nil)
	req.Host, req.Header["Authorization"] = "127.0.0.1:4321", []string{"Bearer s3cret"}
	h.ServeHTTP(rec, req)
	if rec.Header().Get("Allow") != "GET, POST" {
		t.Fatalf("Allow = %q", rec.Header().Get("Allow"))
	}
}

func TestIdentityCreateEndpoint(t *testing.T) {
	const js = "application/json"
	runCases(t, []apiCase{
		{name: "ok", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob"}`, status: 200, want: `"nickname":"bob","npub":"npub1`},
		{name: "not default", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob"}`, status: 200, want: `"default":false,"encrypted":true}}`},
		{name: "default", method: "POST", path: "/v1/identities", ctype: "application/json; charset=utf-8", body: `{"nickname":"bob","default":true}`, status: 200, want: `"default":true,"encrypted":true}}`},
		// The CLI reports a duplicate create as other_error; serve answers 409.
		{name: "duplicate", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"alice"}`, status: 409, want: `"error":"nickname_exists","message":"identity 'alice' already exists"`},
		{name: "case-variant key", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob","Nickname":"eve"}`, status: 400, want: `"user_error"`},
		{name: "only case-variant key", method: "POST", path: "/v1/identities", ctype: js, body: `{"NICKNAME":"bob"}`, status: 400, want: `"user_error"`},
		{name: "duplicate key", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob","nickname":"eve"}`, status: 400, want: `"body must be one JSON object with only the documented fields"`},
		{name: "escaped key", method: "POST", path: "/v1/identities", ctype: js, body: `{"nick\u006eame":"bob"}`, status: 200, want: `"nickname":"bob"`},
		{name: "missing nickname", method: "POST", path: "/v1/identities", ctype: js, body: `{"default":true}`, status: 400, want: `"nickname is required"`},
		{name: "empty nickname", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":""}`, status: 400, want: `"user_error"`},
		{name: "null body", method: "POST", path: "/v1/identities", ctype: js, body: `null`, status: 400, want: `"nickname is required"`},
		{name: "unknown field", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob","password":"x"}`, status: 400, want: `"user_error"`},
		{name: "trailing data", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob"} {}`, status: 400, want: `"user_error"`},
		{name: "not json", method: "POST", path: "/v1/identities", ctype: js, body: `nickname=bob`, status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "POST", path: "/v1/identities", ctype: "text/plain", body: `{"nickname":"bob"}`, status: 415, want: `"user_error"`},
		{name: "no content type", method: "POST", path: "/v1/identities", body: `{"nickname":"bob"}`, status: 415, want: `"user_error"`},
		{name: "locked", method: "POST", path: "/v1/identities", ctype: js, body: `{"nickname":"bob"}`, locked: true, status: 423, want: `"error":"keystore_locked"`},
		{name: "no bearer", method: "POST", path: "/v1/identities", ctype: js, auth: "-", body: `{"nickname":"bob"}`, status: 401, want: `"auth_error"`},
	})

	// The created identity is stored with the vault's password, and the
	// response equals the CLI data for the resulting state.
	h, _ := unlockedHandler(t)
	_, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"carol","default":true}`)
	ks, _ := identity.LoadKeyStore()
	if err := identity.UnlockKeyStore(ks, "pw"); err != nil {
		t.Fatal(err)
	}
	if _, err := identity.GetSecretKey(ks, "carol"); err != nil {
		t.Fatalf("carol not decryptable with the vault password: %v", err)
	}
	want := cliData(t, identity.IdentityView{Nickname: "carol", Npub: ks.Identities["carol"].Npub, Default: true, Encrypted: true})
	if body != want {
		t.Fatalf("got %s\nwant %s", body, want)
	}
	if got := health(t, h); got != `"locked":false,"identity":"carol"` {
		t.Fatalf("/health after create: %s", got)
	}
}

func TestIdentityUseEndpoint(t *testing.T) {
	const js = "application/json"
	runCases(t, []apiCase{
		{name: "ok", method: "POST", path: "/v1/identities/default", ctype: js, body: `{"nickname":"alice"}`, status: 200, want: `"default":true`},
		{name: "unknown", method: "POST", path: "/v1/identities/default", ctype: js, body: `{"nickname":"zed"}`, status: 404, want: `{"ok":false,"error":"identity_not_found","message":"identity 'zed' not found"}`},
		{name: "missing nickname", method: "POST", path: "/v1/identities/default", ctype: js, body: `{}`, status: 400, want: `"nickname is required"`},
		{name: "unknown field", method: "POST", path: "/v1/identities/default", ctype: js, body: `{"nickname":"alice","default":true}`, status: 400, want: `"user_error"`},
		{name: "wrong content type", method: "POST", path: "/v1/identities/default", ctype: "application/x-www-form-urlencoded", body: `nickname=alice`, status: 415, want: `"user_error"`},
		// identity use needs no secret key, so it works while locked (like the CLI).
		{name: "locked", method: "POST", path: "/v1/identities/default", ctype: js, body: `{"nickname":"alice"}`, locked: true, status: 200, want: `"default":true`},
		{name: "no bearer", method: "POST", path: "/v1/identities/default", ctype: js, auth: "-", body: `{"nickname":"alice"}`, status: 401, want: `"auth_error"`},
		{name: "method", method: "GET", path: "/v1/identities/default", status: 405, want: `"user_error"`},
	})

	// An identity another process added after the unlock is found: the
	// existence check runs on the keystore read inside the write.
	h, _ := unlockedHandler(t)
	ks, _ := identity.LoadKeyStore()
	if _, err := identity.CreateIdentityWithPassword(ks, "dave", "pw"); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, h, "POST", "/v1/identities/default", js, "", `{"nickname":"dave"}`)
	ks, _ = identity.LoadKeyStore()
	want := cliData(t, map[string]any{"nickname": "dave", "npub": ks.Identities["dave"].Npub, "default": true, "encrypted": true})
	if code != 200 || body != want || ks.DefaultIdentity != "dave" {
		t.Fatalf("%d %s\nwant %s (default %q)", code, body, want, ks.DefaultIdentity)
	}
	if got := health(t, h); got != `"locked":false,"identity":"dave"` {
		t.Fatalf("/health after use: %s", got)
	}
}

// Parallel creates through serve all land; none overwrites another.
func TestConcurrentIdentityCreates(t *testing.T) {
	h, _ := unlockedHandler(t)
	const n = 12
	var wg sync.WaitGroup
	errs := make(chan string, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", fmt.Sprintf(`{"nickname":"p%d"}`, i)); code != 200 {
				errs <- body
			}
			call(t, h, "GET", "/v1/identities", "", "", "")
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	var got struct{ Data []identity.IdentityView }
	_, body := call(t, h, "GET", "/v1/identities", "", "", "")
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, id := range got.Data {
		names = append(names, id.Nickname)
	}
	sort.Strings(names)
	if len(names) != n+1 {
		t.Fatalf("identities = %v", names)
	}
}

// A streamed body over 1 MiB stops at the MaxBytesReader with 413.
func TestIdentityCreateBodyTooLarge(t *testing.T) {
	h, _ := unlockedHandler(t)
	req := httptest.NewRequest("POST", "/v1/identities", strings.NewReader(`{"nickname":"`+strings.Repeat("x", 1<<20)+`"}`))
	req.ContentLength = -1
	req.Host = "127.0.0.1:4321"
	req.Header.Set("Authorization", "Bearer s3cret")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 413 || !strings.Contains(rec.Body.String(), `"user_error"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
}

// An unreadable keystore is other_error/500 with the CLI's message.
func TestIdentityListCorruptKeystore(t *testing.T) {
	h, _ := unlockedHandler(t)
	dir, _ := dataroot.Dir()
	if err := os.WriteFile(filepath.Join(dir, identity.KeyStoreFile), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, h, "GET", "/v1/identities", "", "", "")
	if code != 500 || !strings.Contains(body, `"error":"other_error","message":"failed to load keystore: failed to parse keystore`) {
		t.Fatalf("%d %s", code, body)
	}
}

// Serve and a CLI writer in the same data dir race; the keystore flock keeps
// every identity from both.
func TestServeAndCLIWritersDoNotLoseUpdates(t *testing.T) {
	h, _ := unlockedHandler(t)
	const n = 6
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", fmt.Sprintf(`{"nickname":"s%d"}`, i)); code != 200 {
				t.Error(body)
			}
		}()
		go func() { // what `hyphae identity create --password-stdin` does
			defer wg.Done()
			ks, err := identity.LoadKeyStore()
			if err == nil {
				err = identity.UnlockKeyStore(ks, "pw")
			}
			if err == nil {
				_, err = identity.CreateIdentityView(ks, fmt.Sprintf("c%d", i), "pw", false)
			}
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	ks, err := identity.LoadKeyStore()
	if err != nil || len(ks.Identities) != 2*n+1 {
		t.Fatalf("identities %d, err %v", len(ks.Identities), err)
	}
}

// A password changed by another process locks the vault on the next write
// instead of leaving it "unlocked" with a stale key; /v1/unlock recovers.
func TestPasswordChangedOnDiskLocksVault(t *testing.T) {
	h, v := unlockedHandler(t)
	ks, _ := identity.LoadKeyStore()
	if err := identity.ChangePassword(ks, "pw", "new pw"); err != nil {
		t.Fatal(err)
	}
	// A write that needs no key still works and notices the change.
	if code, body := call(t, h, "POST", "/v1/identities/default", "application/json", "", `{"nickname":"alice"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if got := health(t, h); got != `"locked":true,"identity":null` {
		t.Fatalf("/health: %s", got)
	}
	code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob"}`)
	if code != 423 || !strings.Contains(body, "password changed on disk") {
		t.Fatalf("%d %s", code, body)
	}
	if rec, body := post(t, h, `{"password":"new pw"}`); rec.Code != 200 {
		t.Fatalf("unlock: %d %s", rec.Code, body)
	}
	if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob"}`); code != 200 || v.password != "new pw" {
		t.Fatalf("%d %s", code, body)
	}
}

// A keystore removed under a running serve locks it too: a create must not
// write a new keystore with the old password.
func TestKeystoreRemovedOnDiskLocksVault(t *testing.T) {
	h, _ := unlockedHandler(t)
	dir, _ := dataroot.Dir()
	if err := os.Remove(filepath.Join(dir, identity.KeyStoreFile)); err != nil {
		t.Fatal(err)
	}
	code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob"}`)
	if code != 423 || !strings.Contains(body, "keystore_locked") {
		t.Fatalf("%d %s", code, body)
	}
	if _, err := os.Stat(filepath.Join(dir, identity.KeyStoreFile)); !os.IsNotExist(err) {
		t.Fatalf("keystore recreated: %v", err)
	}
}
