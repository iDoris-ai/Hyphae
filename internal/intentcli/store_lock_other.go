//go:build !darwin && !linux

package intentcli

import "sync"

// withFileLock is the non-unix stand-in for the flock used on darwin and linux.
var fileLocks sync.Map

func withFileLock(path string, fn func() error) error {
	v, _ := fileLocks.LoadOrStore(path, new(sync.Mutex))
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	return fn()
}
