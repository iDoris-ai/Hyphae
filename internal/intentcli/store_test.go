package intentcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

// viewState opens sk's state and reads nothing from it. The record functions
// that come with the next change replace it in these tests.
func viewState(sk nostr.SecretKey) error {
	return view(sk, func(*identityState) error { return nil })
}

func TestBadIdentity(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if err := viewState(nostr.SecretKey{}); err == nil {
		t.Fatal("zero identity key accepted")
	}
}

func TestStateEncryptedAtRest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	iid := strings.Repeat("ab", 16)
	secret := "bottom-price-450000"
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	orphan := filepath.Join(dir, ".intent-123.tmp")
	if err := os.WriteFile(orphan, []byte("left by a crashed writer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := update(alice, func(st *identityState) error {
		st.Records[iid] = recordDisk{Record: json.RawMessage(`{"goal":"` + secret + `"}`)}
		return nil
	}); err != nil {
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
	if err := viewState(alice); err == nil {
		t.Fatal("tampered state opened")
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
	if err := viewState(alice); err == nil {
		t.Fatal("state with an unknown field read")
	}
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
	if err := viewState(alice); err == nil {
		t.Fatal("plaintext state.json ignored")
	}
	if err := os.Remove(filepath.Join(dir, "state.json")); err != nil {
		t.Fatal(err)
	}
	if err := viewState(alice); err != nil {
		t.Fatal(err)
	}
	hexDir := filepath.Join(home, identity.KeyStoreDirName, "intent", alice.Public().Hex())
	if err := os.MkdirAll(hexDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := viewState(alice); err != nil {
		t.Fatalf("empty directory of the earlier layout refused: %v", err)
	}
	if err := os.WriteFile(filepath.Join(hexDir, "state.json"), []byte(`{}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := viewState(alice); err == nil || !strings.Contains(err.Error(), "move it") {
		t.Fatalf("plaintext state of the earlier layout: %v", err)
	}
}

func TestStateFileMustBeRegular(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	if err := update(alice, func(*identityState) error { return nil }); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(home, "elsewhere")
	if err := os.Rename(filepath.Join(dir, stateFile), target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, stateFile)); err != nil {
		t.Fatal(err)
	}
	if err := viewState(alice); err == nil {
		t.Fatal("symlinked state file followed")
	}
}
