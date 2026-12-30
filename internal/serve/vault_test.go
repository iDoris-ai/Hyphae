package serve

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/keychain"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

type fakeKeychain struct {
	mu     sync.Mutex
	items  map[string]string
	getErr error
	setErr error
}

func newFakeKeychain() *fakeKeychain { return &fakeKeychain{items: map[string]string{}} }

func (f *fakeKeychain) Get(account string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.getErr != nil {
		return "", f.getErr
	}
	pw, ok := f.items[account]
	if !ok {
		return "", keychain.ErrNotFound
	}
	return pw, nil
}

func (f *fakeKeychain) Set(account, password string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.setErr != nil {
		return f.setErr
	}
	f.items[account] = password
	return nil
}

func useDataDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := dataroot.Set(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dataroot.Reset)
	return dir
}

// seedKeystore writes an encrypted keystore holding identity alice.
func seedKeystore(t *testing.T, password string) {
	t.Helper()
	ks, err := identity.LoadKeyStore()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := identity.CreateIdentityWithPassword(ks, "alice", password); err != nil {
		t.Fatal(err)
	}
}

func autoUnlock(v *vault) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.autoUnlockLocked()
}

func post(t *testing.T, h http.Handler, body string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/unlock", strings.NewReader(body))
	req.Host = "127.0.0.1:4321"
	req.Header.Set("Authorization", "Bearer s3cret")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec, strings.TrimSpace(rec.Body.String())
}

func health(t *testing.T, h http.Handler) string {
	t.Helper()
	rec, _ := do(t, h, "GET", "/health", "127.0.0.1:4321", "")
	body := rec.Body.String()
	return body[strings.Index(body, `"locked"`):strings.Index(body, `,"relays"`)]
}

func TestFirstRunCreatesKeystoreAndKeychainItem(t *testing.T) {
	dir := useDataDir(t)
	kc := newFakeKeychain()
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks == nil || !v.ks.Encrypted || v.ks.MasterKey == nil {
		t.Fatalf("not unlocked: %q", v.reason)
	}
	pw := kc.items["acct"]
	if len(pw) != 43 || strings.ContainsAny(pw, "+/=") {
		t.Fatalf("generated password %d bytes, want 43 base64url", len(pw))
	}
	if _, err := os.Stat(filepath.Join(dir, identity.KeyStoreFile)); err != nil {
		t.Fatal(err)
	}
	h := newHandler(4321, "", "dev", v)
	if got := health(t, h); got != `"locked":false,"identity":null` {
		t.Fatal(got)
	}
	// A restart unlocks from the keychain, and identity creation works with
	// the stored password.
	v2 := newVault(kc, "acct")
	autoUnlock(v2)
	if v2.ks == nil {
		t.Fatalf("restart: %q", v2.reason)
	}
	if _, err := identity.CreateIdentityWithPassword(v2.ks, "bob", v2.password); err != nil {
		t.Fatal(err)
	}
}

func TestFirstRunReusesKeychainItem(t *testing.T) {
	useDataDir(t)
	kc := newFakeKeychain()
	kc.items["acct"] = "left-by-a-crashed-run"
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks == nil || v.password != "left-by-a-crashed-run" {
		t.Fatalf("reason %q", v.reason)
	}
}

func TestFirstRunWithoutKeychainCreatesNothing(t *testing.T) {
	dir := useDataDir(t)
	kc := newFakeKeychain()
	kc.getErr = keychain.ErrUnsupported
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks != nil || !strings.Contains(v.reason, "not available") {
		t.Fatalf("reason %q", v.reason)
	}
	if _, err := os.Stat(filepath.Join(dir, identity.KeyStoreFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("keystore written without a keychain: %v", err)
	}
	h := newHandler(4321, "s3cret", "dev", v)
	if rec, body := post(t, h, `{"password":"x"}`); rec.Code != 403 || !strings.Contains(body, `"auth_error"`) {
		t.Fatalf("%d %s", rec.Code, body)
	}
}

func TestUnlockFlow(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "correct horse")
	kc := newFakeKeychain()
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks != nil || !strings.Contains(v.reason, "/v1/unlock") {
		t.Fatalf("reason %q", v.reason)
	}
	h := newHandler(4321, "s3cret", "dev", v)
	if got := health(t, h); got != `"locked":true,"identity":null` {
		t.Fatal(got)
	}
	rec, body := post(t, h, `{"password":"wrong"}`)
	if rec.Code != 403 || body != `{"ok":false,"error":"auth_error","message":"password verification failed"}` {
		t.Fatalf("%d %s", rec.Code, body)
	}
	if len(kc.items) != 0 || v.ks != nil {
		t.Fatal("wrong password stored or unlocked")
	}
	rec, body = post(t, h, `{"password":"correct horse"}`)
	if rec.Code != 200 || body != `{"ok":true,"data":{"stored":"keychain"}}` {
		t.Fatalf("%d %s", rec.Code, body)
	}
	if kc.items["acct"] != "correct horse" {
		t.Fatal("password not stored")
	}
	if got := health(t, h); got != `"locked":false,"identity":"alice"` {
		t.Fatal(got)
	}
	for _, pw := range []string{"correct horse", "wrong"} {
		if rec, body := post(t, h, `{"password":"`+pw+`"}`); rec.Code != 409 || !strings.Contains(body, `"write_conflict"`) {
			t.Fatalf("%d %s", rec.Code, body)
		}
	}
}

func TestAutoUnlockFromKeychain(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	kc := newFakeKeychain()
	kc.items["acct"] = "stale"
	v := newVault(kc, "acct")
	autoUnlock(v)
	if v.ks != nil || !strings.Contains(v.reason, "does not unlock") {
		t.Fatalf("reason %q", v.reason)
	}
	kc.items["acct"] = "pw"
	v = newVault(kc, "acct")
	autoUnlock(v)
	if v.ks == nil || v.ks.MasterKey == nil {
		t.Fatalf("reason %q", v.reason)
	}
}

func TestUnencryptedKeystoreIsUnlocked(t *testing.T) {
	useDataDir(t)
	ks, _ := identity.LoadKeyStore()
	if _, err := identity.CreateIdentity(ks, "plain"); err != nil {
		t.Fatal(err)
	}
	kc := newFakeKeychain()
	kc.getErr = keychain.ErrUnsupported
	v := newVault(kc, "acct")
	autoUnlock(v)
	if got := health(t, newHandler(4321, "", "dev", v)); got != `"locked":false,"identity":"plain"` {
		t.Fatal(got)
	}
}

func TestUnlockKeychainWriteFails(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	kc := newFakeKeychain()
	v := newVault(kc, "acct")
	autoUnlock(v)
	kc.setErr = errors.New("keychain access failed (security exit status 51)")
	h := newHandler(4321, "s3cret", "dev", v)
	rec, body := post(t, h, `{"password":"pw"}`)
	if rec.Code != 503 || !strings.Contains(body, `"other_error"`) || strings.Contains(body, `"pw"`) {
		t.Fatalf("%d %s", rec.Code, body)
	}
	if v.ks != nil {
		t.Fatal("unlocked without storing the password")
	}
}

func TestUnlockRequestValidation(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	v := newVault(newFakeKeychain(), "acct")
	h := newHandler(4321, "s3cret", "dev", v)
	cases := map[string]int{
		``:                     400,
		`not json`:             400,
		`{"password":"pw"} {}`: 400,
		`{"password":""}`:      400,
		`{"password":null}`:    400,
		`{"password":"` + strings.Repeat("x", 4097) + `"}`:           400,
		`{"password":"pw","x":"` + strings.Repeat("y", 1<<20) + `"}`: 413,
		`{"password":"pw"} "` + strings.Repeat("y", 1<<20) + `"`:     413,
	}
	for body, want := range cases {
		req := httptest.NewRequest("POST", "/v1/unlock", strings.NewReader(body))
		req.ContentLength = -1 // streamed: only MaxBytesReader can stop it
		req.Host = "127.0.0.1:4321"
		req.Header.Set("Authorization", "Bearer s3cret")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want || !strings.Contains(rec.Body.String(), `"user_error"`) {
			t.Fatalf("body %.40q: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	// 4096 bytes, the CLI's limit, is checked against the keystore (and wrong).
	if rec, _ := post(t, h, `{"password":"`+strings.Repeat("x", 4096)+`"}`); rec.Code != 403 {
		t.Fatalf("4096 bytes: %d", rec.Code)
	}
	if rec, _ := do(t, h, "GET", "/v1/unlock", "127.0.0.1:4321", "Bearer s3cret"); rec.Code != 405 || rec.Header().Get("Allow") != "POST" {
		t.Fatalf("GET = %d", rec.Code)
	}
	for ct, want := range map[string]int{"": 415, "text/plain": 415, "application/json": 401} {
		req := httptest.NewRequest("POST", "/v1/unlock", strings.NewReader(`{"password":"pw"}`))
		req.Host = "127.0.0.1:4321"
		if want == 415 {
			req.Header.Set("Authorization", "Bearer s3cret")
		}
		req.Header.Set("Content-Type", ct)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want || v.ks != nil {
			t.Fatalf("content type %q = %d", ct, rec.Code)
		}
	}
}

func TestUnlockUnencryptedStoresNothing(t *testing.T) {
	useDataDir(t)
	kc := newFakeKeychain()
	v := newVault(kc, "acct") // as if the auto unlock had failed
	ks, _ := identity.LoadKeyStore()
	if _, err := identity.CreateIdentity(ks, "plain"); err != nil {
		t.Fatal(err)
	}
	rec, body := post(t, newHandler(4321, "s3cret", "dev", v), `{"password":"anything"}`)
	if rec.Code != 409 || !strings.Contains(body, "no password") || len(kc.items) != 0 || v.ks == nil {
		t.Fatalf("%d %s", rec.Code, body)
	}
}

func TestClosedVaultRefuses(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	v := newVault(newFakeKeychain(), "acct")
	v.closed = true
	if rec, _ := post(t, newHandler(4321, "s3cret", "dev", v), `{"password":"pw"}`); rec.Code != 503 || v.ks != nil {
		t.Fatalf("unlock after close = %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	v.withUnlocked(rec, func(*types.KeyStore, string) { t.Fatal("called after close") })
	if rec.Code != 503 {
		t.Fatal(rec.Code)
	}
}

func TestConcurrentUnlockSucceedsOnce(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	v := newVault(newFakeKeychain(), "acct")
	h := newHandler(4321, "s3cret", "dev", v)
	var wg sync.WaitGroup
	codes := make(chan int, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/v1/unlock", strings.NewReader(`{"password":"pw"}`))
			req.Host = "127.0.0.1:4321"
			req.Header.Set("Authorization", "Bearer s3cret")
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			codes <- rec.Code
			_, _ = do(t, h, "GET", "/health", "127.0.0.1:4321", "")
		}()
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[200] != 1 || got[409] != 7 {
		t.Fatalf("codes %v", got)
	}
}

func TestWithUnlocked(t *testing.T) {
	useDataDir(t)
	v := newVault(newFakeKeychain(), "acct")
	rec := httptest.NewRecorder()
	called := false
	v.withUnlocked(rec, func(*types.KeyStore, string) { called = true })
	if called || rec.Code != 423 || !strings.Contains(rec.Body.String(), `"keystore_locked"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	autoUnlock(v)
	v.withUnlocked(httptest.NewRecorder(), func(ks *types.KeyStore, pw string) { called = ks != nil && pw != "" })
	if !called {
		t.Fatal("fn not called once unlocked")
	}
}

// A keystore read error during the stale-key check refuses the request
// instead of running fn with a key the disk may no longer accept.
func TestWithUnlockedFailsClosedOnReadError(t *testing.T) {
	h, v := unlockedHandler(t)
	if err := os.WriteFile(filepath.Join(identity.GetKeyStorePath(), identity.KeyStoreFile), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	v.withUnlocked(rec, func(*types.KeyStore, string) { t.Fatal("fn ran on an unreadable keystore") })
	if rec.Code != 500 || strings.Contains(rec.Body.String(), identity.GetKeyStorePath()) {
		t.Fatalf("%d %s", rec.Code, rec.Body.String())
	}
	if v.copyUnlocked() != nil {
		t.Fatal("copyUnlocked returned a keystore it could not re-read")
	}
	if _, body := call(t, h, "GET", "/health", "", "-", ""); !strings.Contains(body, `"locked":true`) {
		t.Fatalf("/health while the keystore is unreadable: %s", body)
	}
	if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob"}`); code != 500 || !strings.Contains(body, "keystore could not be read") {
		t.Fatalf("%d %s", code, body)
	}
}

// blockingWriter blocks the first Write until release is closed.
type blockingWriter struct {
	*httptest.ResponseRecorder
	writing, release chan struct{}
	once             sync.Once
}

func (b *blockingWriter) Write(p []byte) (int, error) {
	b.once.Do(func() { close(b.writing); <-b.release })
	return b.ResponseRecorder.Write(p)
}

// A client that stops reading must not hold the vault lock: the response is
// written only after the handler has released it.
func TestResponseWrittenOutsideVaultLock(t *testing.T) {
	h, v := unlockedHandler(t)
	bw := &blockingWriter{ResponseRecorder: httptest.NewRecorder(), writing: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest("POST", "/v1/identities", strings.NewReader(`{"nickname":"bob"}`))
		req.Host = "127.0.0.1:4321"
		req.Header.Set("Authorization", "Bearer s3cret")
		req.Header.Set("Content-Type", "application/json")
		h.ServeHTTP(bw, req)
	}()
	<-bw.writing
	free := v.mu.TryLock()
	if free {
		v.mu.Unlock()
	}
	close(bw.release)
	<-done
	if !free || bw.Code != 200 || !strings.Contains(bw.Body.String(), `"nickname":"bob"`) {
		t.Fatalf("lock free during write: %v; %d %s", free, bw.Code, bw.Body.String())
	}
}

// Only a failed bearer check is 401, with WWW-Authenticate; a wrong keystore
// password is 403 auth_error without it.
func TestOnlyBearerIs401(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "correct horse")
	v := newVault(newFakeKeychain(), "acct")
	autoUnlock(v)
	h := newHandler(4321, "s3cret", "dev", v)
	rec, body := do(t, h, "GET", "/v1/contacts", "127.0.0.1:4321", "Bearer nope")
	if rec.Code != 401 || body["error"] != "auth_error" || rec.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatalf("bearer: %d %v %q", rec.Code, body, rec.Header().Get("WWW-Authenticate"))
	}
	rec, out := post(t, h, `{"password":"wrong"}`)
	if rec.Code != 403 || !strings.Contains(out, `"auth_error"`) || rec.Header().Get("WWW-Authenticate") != "" {
		t.Fatalf("unlock: %d %s %v", rec.Code, out, rec.Header())
	}
	if statusFor["auth_error"] != 403 || statusFor["bad_backup_password"] != 403 {
		t.Fatalf("statusFor: %v", statusFor)
	}
}
