package serve

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"
	"sync/atomic"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/keychain"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

const maxPasswordLen = 1024

// vault holds the unlocked keystore and its password in memory. mu guards ks
// and password; status is a lock-free copy for /health, which must not wait
// behind a slow unlock.
type vault struct {
	kc      keychain.Store
	account string

	mu       sync.Mutex
	ks       *types.KeyStore
	password string
	reason   string // why the keystore is locked
	closed   bool   // set at shutdown; no keystore access after it

	status atomic.Pointer[lockStatus]
}

type lockStatus struct {
	locked   bool
	identity *string
}

func newVault(kc keychain.Store, account string) *vault {
	v := &vault{kc: kc, account: account, reason: "the keystore has not been unlocked yet"}
	v.status.Store(&lockStatus{locked: true})
	return v
}

// autoUnlockLocked unlocks with the keychain password, creating an empty
// encrypted keystore and its password on first run. The caller holds mu.
func (v *vault) autoUnlockLocked() {
	if v.ks != nil {
		return
	}
	if err := v.tryAutoUnlock(); err != nil {
		v.reason = err.Error()
		fmt.Fprintf(os.Stderr, "hyphae serve: keystore stays locked: %s\n", v.reason)
	}
}

func (v *vault) tryAutoUnlock() error {
	ks, err := identity.LoadKeyStore()
	if err != nil {
		return fmt.Errorf("keystore could not be read: %w", err)
	}
	var password string
	switch {
	case !ks.StoreExists:
		// Reuse an item left by a run that stored the password but died
		// before writing the keystore; otherwise generate one. The keychain
		// is written first, so a keystore never exists without its password.
		password, err = v.kc.Get(v.account)
		if errors.Is(err, keychain.ErrNotFound) {
			if password, err = newPassword(); err == nil {
				err = v.kc.Set(v.account, password)
			}
		}
		if err != nil {
			return fmt.Errorf("no keystore yet and no keychain to keep its password: %w", err)
		}
		if ks, err = identity.CreateEncryptedKeyStore(password); err != nil {
			return fmt.Errorf("could not create the keystore: %w", err)
		}
	case !ks.Encrypted:
		// A keystore without a password needs no unlock.
	default:
		password, err = v.kc.Get(v.account)
		if err != nil {
			return fmt.Errorf("%w; POST /v1/unlock with the keystore password", err)
		}
		if identity.UnlockKeyStore(ks, password) != nil {
			return errors.New("the keychain password does not unlock the keystore; POST /v1/unlock with the keystore password")
		}
	}
	v.setUnlockedLocked(ks, password)
	return nil
}

// unlock verifies password against the keystore on disk, stores it in the
// keychain and unlocks. Once unlocked it refuses every call, so it cannot be
// used to test passwords.
func (v *vault) unlock(password string) (int, string, string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return http.StatusServiceUnavailable, common.ErrCodeOther, "serve is shutting down"
	}
	if v.ks != nil {
		return http.StatusConflict, common.ErrCodeWriteConflict, "keystore is already unlocked"
	}
	ks, err := identity.LoadKeyStore()
	if err != nil {
		return http.StatusInternalServerError, common.ErrCodeOther, "keystore could not be read"
	}
	if !ks.StoreExists {
		return http.StatusUnauthorized, common.ErrCodeAuth, "keystore is not available for password verification"
	}
	if !ks.Encrypted { // created without a password after the auto unlock failed
		v.setUnlockedLocked(ks, "")
		return http.StatusConflict, common.ErrCodeWriteConflict, "keystore has no password; it is now unlocked"
	}
	if identity.UnlockKeyStore(ks, password) != nil {
		return http.StatusUnauthorized, common.ErrCodeAuth, "password verification failed"
	}
	if err := v.kc.Set(v.account, password); err != nil {
		v.reason = err.Error()
		return http.StatusServiceUnavailable, common.ErrCodeOther, "could not store the password, keystore stays locked: " + err.Error()
	}
	v.setUnlockedLocked(ks, password)
	return http.StatusOK, "", ""
}

func (v *vault) setUnlockedLocked(ks *types.KeyStore, password string) {
	v.ks, v.password, v.reason = ks, password, ""
	st := &lockStatus{}
	if id, ok := ks.Identities[ks.DefaultIdentity]; ok {
		name := id.Nickname
		st.identity = &name
	}
	v.status.Store(st)
}

// withUnlocked runs fn with the unlocked keystore under mu, or answers 423
// keystore_locked. /v1 endpoints that write the keystore use it (serialized).
func (v *vault) withUnlocked(w http.ResponseWriter, fn func(ks *types.KeyStore, password string)) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		writeError(w, http.StatusServiceUnavailable, common.ErrCodeOther, "serve is shutting down")
		return
	}
	v.lockIfStaleLocked()
	if v.ks == nil {
		writeError(w, http.StatusLocked, common.ErrCodeKeystoreLocked, "keystore is locked: "+v.reason)
		return
	}
	fn(v.ks, v.password)
	if v.lockIfStaleLocked(); v.ks != nil { // fn may have changed the default identity
		v.setUnlockedLocked(v.ks, v.password)
	}
}

// lockIfStaleLocked locks if the disk keystore's password changed; caller holds mu.
func (v *vault) lockIfStaleLocked() {
	if disk, err := identity.LoadKeyStore(); v.ks != nil && err == nil && !identity.KeyMatches(disk, v.ks) {
		v.ks, v.password, v.reason = nil, "", "the keystore password changed on disk; POST /v1/unlock with the new one"
		v.status.Store(&lockStatus{locked: true})
	}
}

func newPassword() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
