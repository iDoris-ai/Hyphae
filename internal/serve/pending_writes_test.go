package serve

import (
	"strings"
	"testing"
)

// While a first-start migration is pending the next start clears the data
// dir, so writes must be refused (not silently lost); reads still work.
func TestWritesRefusedWhileMigrationPending(t *testing.T) {
	useDataDir(t)
	v := newVault(newFakeKeychain(), "acct")
	v.pending, v.reason = true, "the first-start migration of the old data is pending"
	v.migrating.Store(true)
	h := newHandler(4321, "s3cret", "dev", v)
	for _, c := range []struct{ method, path, body string }{
		{"PUT", "/v1/relays", `{"relays":["wss://relay.example"]}`},
		{"POST", "/v1/contacts", `{"nickname":"a","npub":"npub1x"}`},
		{"DELETE", "/v1/contacts/a", ""},
		{"PATCH", "/v1/contacts/a", `{"nickname":"b"}`},
	} {
		code, body := call(t, h, c.method, c.path, "application/json", "", c.body)
		if code != 423 || !strings.Contains(body, `"keystore_locked"`) || !strings.Contains(body, "migration") {
			t.Fatalf("%s %s: %d %s", c.method, c.path, code, body)
		}
	}
	if code, body := call(t, h, "GET", "/v1/relays", "", "", ""); code == 423 {
		t.Fatalf("reads must still work while migrating: %d %s", code, body)
	}
	v.migrating.Store(false)
	if code, _ := call(t, h, "PUT", "/v1/relays", "application/json", "", `{"relays":["wss://relay.example"]}`); code == 423 {
		t.Fatal("writes must work once no migration is pending")
	}
}
