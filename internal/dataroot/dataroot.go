// Package dataroot resolves the directory that holds all Hyphae state
// (keystore.json, messages.db, relays.json, outbox, daemon.lock, ...).
// The default is ~/.hyphae; the global --data-dir flag replaces it with an
// absolute path whose contents use the same layout (no extra .hyphae level).
package dataroot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
)

// DirName is the default data directory name under the user's home.
const DirName = ".hyphae"

var override atomic.Pointer[string]

// Set makes dir the data root for the rest of the process. dir must be an
// absolute path; it is cleaned but not created here (callers create the
// directory with 0700, as they always have for ~/.hyphae).
func Set(dir string) error {
	if dir == "" || !filepath.IsAbs(dir) {
		return fmt.Errorf("--data-dir must be an absolute path, got %q", dir)
	}
	clean := filepath.Clean(dir)
	override.Store(&clean)
	return nil
}

// Reset drops an override set by Set. Tests use it to restore the default.
func Reset() { override.Store(nil) }

// Dir returns the data root without creating it: the --data-dir override when
// set, otherwise $HOME/.hyphae.
func Dir() (string, error) {
	if p := override.Load(); p != nil {
		return *p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if home == "" {
		return "", errors.New("home directory is empty")
	}
	return filepath.Join(home, DirName), nil
}
