package identity

import (
	"testing"

	"github.com/iDoris-ai/hyphae/pkg/types"
)

func encryptedStore(t *testing.T, password string) *types.KeyStore {
	t.Helper()
	salt, ver, err := createVerification(password)
	if err != nil {
		t.Fatal(err)
	}
	return &types.KeyStore{Encrypted: true, Salt: salt, Verification: ver}
}

func TestKeyMatches(t *testing.T) {
	disk := encryptedStore(t, "pw-one")
	mem := &types.KeyStore{Encrypted: true, Salt: disk.Salt, Verification: disk.Verification}
	if err := unlockKeyStoreMemory(mem, "pw-one"); err != nil {
		t.Fatal(err)
	}
	if !KeyMatches(disk, mem) {
		t.Fatal("same password must match")
	}
	if KeyMatches(encryptedStore(t, "pw-two"), mem) {
		t.Fatal("a keystore re-encrypted with another password must not match")
	}
	if KeyMatches(&types.KeyStore{}, mem) || KeyMatches(disk, &types.KeyStore{}) {
		t.Fatal("encrypted and unencrypted stores must not match")
	}
	if KeyMatches(disk, &types.KeyStore{Encrypted: true}) {
		t.Fatal("a locked in-memory store (no master key) must not match")
	}
	if !KeyMatches(&types.KeyStore{}, &types.KeyStore{}) {
		t.Fatal("two unencrypted stores match")
	}
}
