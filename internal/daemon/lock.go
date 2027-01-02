package daemon

import "io"

// ErrHomeLocked reports that another writer (`hyphae daemon` or `hyphae serve`)
// already holds daemon.lock for this data directory.
var ErrHomeLocked = errDaemonHomeLocked

// AcquireHomeLock takes the single-writer daemon.lock for the current data
// directory, the same lock `hyphae daemon` holds. Close releases it.
func AcquireHomeLock() (io.Closer, error) {
	lock, err := acquireDaemonHomeLock()
	if err != nil {
		return nil, err
	}
	return lock, nil
}
