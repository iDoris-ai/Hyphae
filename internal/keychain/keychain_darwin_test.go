//go:build darwin

package keychain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

func TestInvalidAccountNeverRunsSecurity(t *testing.T) {
	for _, acct := range []string{"", "a b", "a\nadd-generic-password", "a;b"} {
		if err := (login{}).Set(acct, "pw"); err == nil || err.Error() != "invalid keychain account" {
			t.Fatalf("%q: %v", acct, err)
		}
	}
}

// TestLoginKeychainRoundTrip writes, reads, replaces and deletes a real item
// under a random account. It needs a login keychain, so it only runs with
// HYPHAE_KEYCHAIN_TEST set.
func TestLoginKeychainRoundTrip(t *testing.T) {
	if os.Getenv("HYPHAE_KEYCHAIN_TEST") == "" {
		t.Skip("set HYPHAE_KEYCHAIN_TEST=1 to use the real login keychain")
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	acct := "hyphae-test-" + hex.EncodeToString(b)
	s := login{}
	t.Cleanup(func() { _ = s.delete(acct) })

	if _, err := s.Get(acct); !errors.Is(err, ErrNotFound) {
		t.Fatalf("fresh account: %v", err)
	}
	for _, pw := range []string{"pässwörd 密码 \"x\" -X", "second"} {
		if err := s.Set(acct, pw); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(acct)
		if err != nil || got != pw {
			t.Fatalf("got %q, %v", got, err)
		}
	}
	if err := s.delete(acct); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(acct); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}
