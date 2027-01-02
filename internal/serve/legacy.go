package serve

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

const maxLegacyKeystore = 4 << 20

// identityImportLegacy merges the identities and contacts of an old Hyphae
// data directory ({"from": "/abs/.hyphae"}) into this one. The old directory
// is only read; its keystore password (if any) comes in the body.
func (h *handler) identityImportLegacy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		From     string `json:"from"`
		Password string `json:"password"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if !filepath.IsAbs(body.From) || len(body.Password) > maxPasswordLen { // the CLI's stdin limit
		writeError(w, http.StatusBadRequest, common.ErrCodeUser, "from must be an absolute path and password at most 4096 bytes")
		return
	}
	unlocked := false // 423 before touching the old directory
	if h.vault.withUnlocked(w, func(*types.KeyStore, string) { unlocked = true }); !unlocked {
		return
	}
	data, release, err := readLegacyKeystore(filepath.Clean(body.From))
	if err != nil {
		reply(w)(nil, err)
		return
	}
	defer release() // holds the old daemon.lock until the merge is done
	var old *types.KeyStore
	if !withKDF(w, r, func() { old, err = identity.OpenLegacyKeyStore(data, body.Password) }) {
		return
	}
	if err != nil {
		reply(w)(nil, err)
		return
	}
	h.vault.withUnlocked(w, func(ks *types.KeyStore, _ string) {
		reply(w)(identity.MergeKeyStore(ks, old))
	})
}

func userErr(format string, a ...any) error {
	return common.NewExitError(common.ErrCodeUser, fmt.Errorf(format, a...))
}

// pathErr drops the path from a *fs.PathError, keeping its cause.
func pathErr(err error) error {
	if pe, ok := err.(*fs.PathError); ok {
		return pe.Err
	}
	return err
}

func ownedBy(fi fs.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// within reports whether path is dir or inside it.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// readLegacyKeystore reads from/keystore.json and writes nothing under from.
// from must be a real directory owned by this user, apart from the data
// directory, and its daemon.lock must be free; release drops that lock.
func readLegacyKeystore(from string) ([]byte, func(), error) {
	fi, err := os.Lstat(from)
	if err != nil {
		return nil, nil, userErr("from: %v", pathErr(err))
	}
	if !fi.IsDir() || !ownedBy(fi) {
		return nil, nil, userErr("from must be a directory owned by the current user, not a symlink")
	}
	dir, err := dataroot.Dir()
	if err != nil {
		return nil, nil, err
	}
	realFrom, err1 := filepath.EvalSymlinks(from)
	realDir, err2 := filepath.EvalSymlinks(dir)
	if err1 != nil || err2 != nil || within(realFrom, realDir) || within(realDir, realFrom) {
		return nil, nil, userErr("from must not be, contain or lie inside this data directory")
	}
	root, err := os.OpenRoot(from)
	if err != nil {
		return nil, nil, userErr("from: %v", pathErr(err))
	}
	var lock *os.File
	release := func() {
		if lock != nil {
			lock.Close() // drops the flock
		}
		root.Close()
	}
	data, err := func() ([]byte, error) {
		if rfi, err := root.Stat("."); err != nil || !os.SameFile(fi, rfi) {
			return nil, userErr("from changed while it was being opened")
		}
		if lock, err = lockLegacyDaemon(root, from); err != nil {
			return nil, err
		}
		f, err := openRegular(root, "keystore.json")
		if errors.Is(err, fs.ErrNotExist) {
			return nil, userErr("%s has no keystore.json", from)
		} else if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxLegacyKeystore+1))
		if err == nil && len(data) > maxLegacyKeystore {
			err = userErr("keystore.json in from is too large")
		}
		return data, err
	}()
	if err != nil {
		release()
		return nil, nil, err
	}
	return data, release, nil
}

// openRegular opens name read-only and non-blocking (a FIFO cannot stall
// it) and requires a regular file owned by this user, not a symlink.
func openRegular(root *os.Root, name string) (*os.File, error) {
	bad := userErr("%s in from is not a regular file owned by the current user", name)
	lfi, err := root.Lstat(name)
	if err != nil || !lfi.Mode().IsRegular() {
		return nil, cmp.Or(err, bad)
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	// The same inode as the Lstat: not swapped for a symlink or FIFO meanwhile.
	if fi, err := f.Stat(); err != nil || !os.SameFile(lfi, fi) || !ownedBy(fi) {
		f.Close()
		return nil, bad
	}
	return f, nil
}

// lockLegacyDaemon takes from/daemon.lock (never creating it) so no daemon or
// serve runs on from meanwhile; a held lock is write_conflict.
func lockLegacyDaemon(root *os.Root, from string) (*os.File, error) {
	f, err := openRegular(root, "daemon.lock")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil // no daemon ever ran there, or a Hyphae without the lock
	} else if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, common.NewExitError(common.ErrCodeWriteConflict, fmt.Errorf("a hyphae daemon or serve is running on %s; stop it first", from))
		}
		return nil, fmt.Errorf("lock daemon.lock in from: %w", err)
	}
	return f, nil
}
