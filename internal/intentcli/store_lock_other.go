//go:build !darwin && !linux

package intentcli

import (
	"errors"
	"os"
)

// withFileLock fails closed, as the keystore lock does: an in-process mutex
// would let two Hyphae processes overwrite each other's state.
func withFileLock(string, func() error) error {
	return errors.New("intent store: file locking is unsupported on this platform")
}

func readRegular(path string) ([]byte, error) { return os.ReadFile(path) }
