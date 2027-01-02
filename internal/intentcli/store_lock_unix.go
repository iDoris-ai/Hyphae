//go:build darwin || linux

package intentcli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"syscall"
)

// withFileLock holds an exclusive flock on path while fn runs. The lock file
// is never deleted, so every writer locks the same inode.
func withFileLock(path string, fn func() error) error {
	// O_NOFOLLOW and O_NONBLOCK: a symlink or FIFO planted at path fails here
	// instead of redirecting the chmod and lock or blocking forever.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return fmt.Errorf("intent store: open lock: %w", err)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return errors.New("intent store: lock path is not a regular file")
	}
	if err := f.Chmod(0600); err != nil {
		return fmt.Errorf("intent store: lock mode: %w", err)
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("intent store: lock: %w", err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return fn()
}

// readRegular reads path the way the lock is opened: a symlink or FIFO there
// fails instead of being followed or blocking while the lock is held.
func readRegular(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("intent store: %s is not a regular file", path)
	}
	return io.ReadAll(f)
}
