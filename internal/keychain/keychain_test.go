package keychain

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAccount(t *testing.T) {
	a := Account("/tmp/hyphae/data")
	if len(a) != 64 {
		t.Fatalf("account %q", a)
	}
	for _, same := range []string{"/tmp/hyphae/data/", "/tmp/hyphae/./data", "/tmp//hyphae/data"} {
		if Account(same) != a {
			t.Fatalf("%q maps to a different account", same)
		}
	}
	if Account("/tmp/hyphae/data2") == a {
		t.Fatal("different data dirs share an account")
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	for _, pw := range []string{"x", "pässwörd 密码", `a "b" -X \n`, string(make([]byte, 1024))} {
		got, err := decode(encode(pw))
		if err != nil || got != pw {
			t.Fatalf("%q: %q %v", pw, got, err)
		}
	}
	if _, err := decode("not base64!"); err == nil {
		t.Fatal("decode accepted garbage")
	}
}

func TestDisableEnv(t *testing.T) {
	t.Setenv(DisableEnv, "1")
	s := Login()
	if _, err := s.Get("a"); !errors.Is(err, ErrDisabled) || err.Error() != "keychain disabled by HYPHAE_KEYCHAIN_DISABLE" {
		t.Fatal(err)
	}
	if err := s.Set("a", "b"); !errors.Is(err, ErrDisabled) {
		t.Fatal(err)
	}
}

func TestAccountResolvesSymlinks(t *testing.T) {
	real := t.TempDir()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if Account(link) != Account(real) {
		t.Fatal("a symlinked data dir must map to the same keychain account")
	}
}
