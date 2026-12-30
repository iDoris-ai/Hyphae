// Package keychain keeps the keystore password of a data directory in the
// macOS login keychain. Other platforms have no implementation: Login returns
// a Store whose methods fail with ErrUnsupported (ErrDisabled under DisableEnv).
package keychain

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
)

// Service is the keychain service name of every Hyphae item.
const Service = "ai.idoris.hyphae"

// DisableEnv, set to "1", makes Login return a Store whose methods fail with
// ErrDisabled. Tests that run the real binary use it so they never touch the
// user's keychain.
const DisableEnv = "HYPHAE_KEYCHAIN_DISABLE"

var (
	ErrNotFound    = errors.New("no keychain item for this data directory")
	ErrUnsupported = errors.New("the macOS keychain is not available on this platform")
	ErrDisabled    = errors.New("keychain disabled by " + DisableEnv)
)

// Store reads and writes one password per account. Set replaces any old item.
// Errors never contain the password.
type Store interface {
	Get(account string) (string, error)
	Set(account, password string) error
}

// Account is the keychain account for a data directory: the hex SHA-256 of its
// absolute path with symlinks resolved (so /var/x and /private/var/x share one
// item), so different data directories never share an item. The directory
// should already exist; if it can't be resolved the cleaned absolute path is used.
func Account(dataDir string) string {
	if abs, err := filepath.Abs(dataDir); err == nil {
		dataDir = abs
	}
	if real, err := filepath.EvalSymlinks(dataDir); err == nil {
		dataDir = real
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	return hex.EncodeToString(sum[:])
}

// Login returns the login-keychain Store for this platform.
func Login() Store {
	if os.Getenv(DisableEnv) == "1" {
		return disabled{}
	}
	return platformStore()
}

type disabled struct{}

func (disabled) Get(string) (string, error) { return "", ErrDisabled }
func (disabled) Set(string, string) error   { return ErrDisabled }

type unsupported struct{}

func (unsupported) Get(string) (string, error) { return "", ErrUnsupported }
func (unsupported) Set(string, string) error   { return ErrUnsupported }

// The item holds base64url(password): `security find-generic-password -w`
// prints non-ASCII data as hex, which would be ambiguous for raw passwords.
func encode(password string) string { return base64.RawURLEncoding.EncodeToString([]byte(password)) }

func decode(data string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(data)
	if err != nil {
		return "", errors.New("keychain item is not in the expected format")
	}
	return string(b), nil
}
