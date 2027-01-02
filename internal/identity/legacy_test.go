package identity

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// legacyBytes writes a keystore in its own data directory (encrypted with
// password unless it is "") and returns its keystore.json bytes.
func legacyBytes(t *testing.T, password string, keys map[string]nostr.SecretKey, contacts map[string]string) []byte {
	t.Helper()
	prev, _ := dataroot.Dir()
	dir := filepath.Join(t.TempDir(), "old")
	if err := dataroot.Set(dir); err != nil {
		t.Fatal(err)
	}
	defer dataroot.Set(prev)
	ks, _ := LoadKeyStore()
	for _, nick := range slices.Sorted(func(yield func(string) bool) {
		for k := range keys {
			if !yield(k) {
				return
			}
		}
	}) {
		if _, err := ImportIdentityWithPassword(ks, nick, password, keys[nick], false); err != nil {
			t.Fatal(err)
		}
	}
	for nick, npub := range contacts {
		if err := AddContact(ks, nick, npub); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join(dir, KeyStoreFile))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// target makes an encrypted keystore holding alice in a fresh data
// directory and returns it unlocked, with alice's key.
func target(t *testing.T) (*types.KeyStore, nostr.SecretKey) {
	t.Helper()
	if err := dataroot.Set(filepath.Join(t.TempDir(), "data")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dataroot.Reset)
	alice := nostr.Generate()
	ks, _ := LoadKeyStore()
	if _, err := ImportIdentityWithPassword(ks, "alice", "pw", alice, true); err != nil {
		t.Fatal(err)
	}
	ks, _ = LoadKeyStore()
	if err := UnlockKeyStore(ks, "pw"); err != nil {
		t.Fatal(err)
	}
	return ks, alice
}

func code(err error) string {
	var e *common.ExitError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestOpenLegacyKeyStore(t *testing.T) {
	target(t)
	enc := legacyBytes(t, "oldpw", map[string]nostr.SecretKey{"bob": nostr.Generate()}, nil)
	for _, c := range []struct {
		data     []byte
		password string
		want     string
	}{
		{[]byte("not json"), "", common.ErrCodeUser},
		{enc, "", common.ErrCodeBadBackupPassword},
		{enc, "wrong", common.ErrCodeBadBackupPassword},
	} {
		if _, err := OpenLegacyKeyStore(c.data, c.password); code(err) != c.want {
			t.Errorf("%q: %v, want %s", c.password, err, c.want)
		}
	}
	old, err := OpenLegacyKeyStore(enc, "oldpw")
	if err != nil || old.MasterKey == nil {
		t.Fatalf("%v", err)
	}
	plain := legacyBytes(t, "", map[string]nostr.SecretKey{"bob": nostr.Generate()}, nil)
	if old, err := OpenLegacyKeyStore(plain, ""); err != nil || old.Encrypted {
		t.Fatalf("plaintext: %v", err)
	}
}

func TestMergeKeyStore(t *testing.T) {
	ks, alice := target(t)
	bob, dave := nostr.Generate(), nostr.Generate()
	carol := common.EncodeNpub(nostr.Generate().Public())
	data := legacyBytes(t, "oldpw", map[string]nostr.SecretKey{"bob": bob, "dave": dave, "alias": alice}, map[string]string{"carol": carol})
	old, err := OpenLegacyKeyStore(data, "oldpw")
	if err != nil {
		t.Fatal(err)
	}
	view, err := MergeKeyStore(ks, old)
	if err != nil {
		t.Fatal(err)
	}
	want := LegacyImportView{Identities: []string{"bob", "dave"}, SkippedIdentities: []string{"alias"}, Contacts: []string{"carol"}, SkippedContacts: []string{}}
	if got, _ := json.Marshal(view); string(got) != string(must(json.Marshal(want))) {
		t.Fatalf("view = %s", got)
	}
	// On disk, re-encrypted under the target password, with the old keys.
	disk, _ := LoadKeyStore()
	if err := UnlockKeyStore(disk, "pw"); err != nil {
		t.Fatal(err)
	}
	for nick, sk := range map[string]nostr.SecretKey{"bob": bob, "dave": dave} {
		got, err := GetSecretKey(disk, nick)
		if err != nil || got != sk || disk.Identities[nick].Nsec == common.EncodeNsec(sk) {
			t.Fatalf("%s: %v", nick, err)
		}
	}
	if disk.DefaultIdentity != "alice" || disk.Contacts["carol"].Npub != carol {
		t.Fatalf("default %q contacts %v", disk.DefaultIdentity, disk.Contacts)
	}
	// Again: everything is already there.
	view, err = MergeKeyStore(ks, old)
	if err != nil || len(view.Identities) != 0 || len(view.SkippedIdentities) != 3 || !slices.Equal(view.SkippedContacts, []string{"carol"}) {
		t.Fatalf("%+v %v", view, err)
	}
}

func TestMergeKeyStoreRefuses(t *testing.T) {
	ks, _ := target(t)
	open := func(keys map[string]nostr.SecretKey, contacts map[string]string) *types.KeyStore {
		old, err := OpenLegacyKeyStore(legacyBytes(t, "oldpw", keys, contacts), "oldpw")
		if err != nil {
			t.Fatal(err)
		}
		return old
	}
	tampered := open(map[string]nostr.SecretKey{"bob": nostr.Generate()}, nil)
	tampered.Identities["bob"].Npub = common.EncodeNpub(nostr.Generate().Public())
	badContact := open(map[string]nostr.SecretKey{"xan": nostr.Generate()}, nil)
	badContact.Contacts["eve"] = &types.Contact{Nickname: "eve", Npub: "npub1nope"}
	for name, c := range map[string]struct {
		old  *types.KeyStore
		want string
	}{
		"nickname taken by another key": {open(map[string]nostr.SecretKey{"alice": nostr.Generate()}, nil), common.ErrCodeNicknameExists},
		"key does not match its npub":   {tampered, common.ErrCodeInvalidKey},
		"invalid contact":               {badContact, common.ErrCodeUser},
	} {
		if _, err := MergeKeyStore(ks, c.old); code(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	// A contact name already used for another npub; the whole merge is refused.
	_ = AddContact(ks, "carol", common.EncodeNpub(nostr.Generate().Public()))
	before, _ := os.ReadFile(filepath.Join(GetKeyStorePath(), KeyStoreFile))
	clash := open(map[string]nostr.SecretKey{"zed": nostr.Generate()}, map[string]string{"carol": common.EncodeNpub(nostr.Generate().Public())})
	if _, err := MergeKeyStore(ks, clash); code(err) != common.ErrCodeNicknameExists {
		t.Fatalf("contact clash: %v", err)
	}
	if after, _ := os.ReadFile(filepath.Join(GetKeyStorePath(), KeyStoreFile)); string(after) != string(before) {
		t.Fatal("a refused merge wrote")
	}
	locked, _ := LoadKeyStore() // not unlocked
	if _, err := MergeKeyStore(locked, open(map[string]nostr.SecretKey{"yan": nostr.Generate()}, nil)); code(err) != common.ErrCodeKeystoreLocked {
		t.Fatalf("locked: %v", err)
	}
}

// With no default identity, the old default is adopted.
func TestMergeKeyStoreAdoptsDefault(t *testing.T) {
	if err := dataroot.Set(filepath.Join(t.TempDir(), "data")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(dataroot.Reset)
	ks, err := CreateEncryptedKeyStore("pw")
	if err != nil {
		t.Fatal(err)
	}
	old, _ := OpenLegacyKeyStore(legacyBytes(t, "", map[string]nostr.SecretKey{"bob": nostr.Generate()}, nil), "")
	if _, err := MergeKeyStore(ks, old); err != nil || ks.DefaultIdentity != "bob" {
		t.Fatalf("default %q: %v", ks.DefaultIdentity, err)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
