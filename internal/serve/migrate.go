package serve

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const (
	migrateMarker  = ".migrated-from-agent24"
	migratePending = ".migrate-pending"
	migrateStaging = ".migrate-staging"
	// migrateDiscarded keeps what a migration retry cleared out of the data
	// directory, so nothing written there is ever deleted.
	migrateDiscarded = ".migrate-discarded"
)

// skipOnMigrate are the old directory's lock files, which belong to the old
// processes, the SQLite shared-memory index, which SQLite rebuilds, and the
// names this migration itself uses.
var skipOnMigrate = map[string]bool{"daemon.lock": true, "outbox.json.lock": true, "keystore.json.lock": true, "messages.db-shm": true,
	migrateMarker: true, migratePending: true, migrateStaging: true, migrateDiscarded: true}

// migrateLegacy runs on the first start of a data directory that Agent24
// laid out as <root>/components/hyphae/data: it copies Agent24's old Hyphae
// home, <root>/comm/hyphae-home/.hyphae, into the empty data directory. The
// old directory is never written. The caller holds this data directory's
// daemon.lock. It returns true while the migration is pending (skipped
// because the old daemon runs, or failed): the data directory then holds
// only the pending marker, serve must not create a keystore, and the next
// start clears what this run wrote and tries again.
func migrateLegacy(dir string) bool {
	msg, pending, err := migrate(dir)
	switch {
	case err != nil && pending: // the pending marker licenses the clear
		clearDataDir(dir)
		msg = "first-start migration failed, will retry on the next start: " + err.Error()
	case err != nil:
		msg = "no first-start migration: " + err.Error()
	}
	if msg != "" {
		fmt.Fprintf(os.Stderr, "hyphae serve: %s\n", msg)
	}
	return pending
}

func migrate(dir string) (string, bool, error) {
	parent := filepath.Dir
	shape := filepath.Base(dir) == "data" && filepath.Base(parent(dir)) == "hyphae" && filepath.Base(parent(parent(dir))) == "components"
	names, err := dataDirNames(dir)
	if err != nil {
		return "", false, err
	}
	if shape && names[migratePending] && !names[migrateMarker] {
		clearDataDir(dir) // serve itself wrote nothing of value while pending
		names = map[string]bool{migratePending: true}
	}
	if delete(names, migratePending); len(names) != 0 {
		return "", false, nil
	}
	pendingPath := filepath.Join(dir, migratePending)
	if !shape {
		return "no first-start migration: the data directory is not <root>/components/hyphae/data", false, nil
	}
	from := filepath.Join(parent(parent(parent(dir))), "comm", "hyphae-home", ".hyphae")
	fi, err := os.Lstat(from)
	if errors.Is(err, fs.ErrNotExist) {
		_ = os.Remove(pendingPath)
		return "no first-start migration: no old data at " + from, false, nil
	}
	// Old data that can never be migrated is not pending: serve starts fresh.
	if err != nil || !fi.IsDir() || !ownedBy(fi) {
		_ = os.Remove(pendingPath)
		return "", false, fmt.Errorf("%s is not a directory owned by the current user", from)
	}
	realFrom, err1 := filepath.EvalSymlinks(from)
	realDir, err2 := filepath.EvalSymlinks(dir)
	if err1 != nil || err2 != nil || within(realFrom, realDir) || within(realDir, realFrom) {
		_ = os.Remove(pendingPath)
		return "", false, fmt.Errorf("%s overlaps the data directory", from)
	}
	if err := os.WriteFile(pendingPath, nil, 0o600); err != nil {
		return "", false, err
	}
	root, err := os.OpenRoot(from)
	if err != nil {
		return "", true, err
	}
	defer root.Close()
	if rfi, err := root.Stat("."); err != nil || !os.SameFile(fi, rfi) {
		return "", true, fmt.Errorf("%s changed while it was being opened", from)
	}
	lock, err := lockLegacyDaemon(root, from)
	if err != nil {
		return "first-start migration skipped, keystore stays locked, will retry on the next start: " + err.Error(), true, nil
	}
	if lock != nil {
		defer lock.Close()
	}
	fmt.Fprintf(os.Stderr, "hyphae serve: first-start migration: copying %s\n", from)
	staging := filepath.Join(dir, migrateStaging)
	before, err := copyTree(root, staging)
	if err != nil {
		return "", true, err
	}
	// Copied while nothing held daemon.lock; if a CLI command still wrote,
	// the sizes or times differ and the copy is not trusted.
	if after, err := copyTree(root, ""); err != nil || after != before {
		return "", true, errors.New("the old data changed while it was being copied")
	}
	if err := checkpointCopy(filepath.Join(staging, "messages.db")); err != nil {
		return "", true, fmt.Errorf("copied messages.db: %w", err)
	}
	entries, err := os.ReadDir(staging)
	if err != nil {
		return "", true, err
	}
	for _, e := range entries {
		target := filepath.Join(dir, e.Name())
		if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			return "", true, fmt.Errorf("%s appeared in the data directory during the migration", e.Name())
		}
		if err := os.Rename(filepath.Join(staging, e.Name()), target); err != nil {
			return "", true, err
		}
	}
	marker, _ := json.Marshal(map[string]string{"from": from, "at": time.Now().UTC().Format(time.RFC3339)})
	if err := errors.Join(syncDir(dir), os.WriteFile(filepath.Join(dir, migrateMarker), append(marker, '\n'), 0o600), syncDir(dir)); err != nil {
		return "", true, err
	}
	_ = os.Remove(staging)
	_ = os.Remove(pendingPath)
	return fmt.Sprintf("migrated %d entries from %s (the old directory is kept)", len(entries), from), false, nil
}

// dataDirNames lists dir's entries except daemon.lock.
func dataDirNames(dir string) (map[string]bool, error) {
	entries, err := os.ReadDir(dir)
	names := map[string]bool{}
	for _, e := range entries {
		names[e.Name()] = true
	}
	delete(names, "daemon.lock")
	return names, err
}

// clearDataDir empties dir for a migration retry, keeping the held
// daemon.lock and the pending marker. Only called while that marker
// licenses it. The staging directory is this migration's own and is
// removed; anything else (a partly moved copy, or a keystore a CLI command
// wrote while serve waited, which daemon.lock does not prevent) is moved
// into migrateDiscarded/<time> rather than deleted, and logged.
func clearDataDir(dir string) {
	names, _ := dataDirNames(dir)
	delete(names, migratePending)
	delete(names, migrateDiscarded)
	if names[migrateStaging] {
		_ = os.RemoveAll(filepath.Join(dir, migrateStaging))
		delete(names, migrateStaging)
	}
	if len(names) == 0 {
		return
	}
	keep := filepath.Join(dir, migrateDiscarded, time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := os.MkdirAll(keep, 0o700); err != nil {
		return
	}
	for name := range names {
		if os.Rename(filepath.Join(dir, name), filepath.Join(keep, name)) == nil {
			fmt.Fprintf(os.Stderr, "hyphae serve: before retrying the migration, moved %s to %s\n", name, keep)
		}
	}
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// copyTree copies the regular files and directories under root into dst
// (owner-only permissions, never following a symlink) and returns a
// fingerprint of what it copied. With dst "" it only fingerprints.
func copyTree(root *os.Root, dst string) (string, error) {
	var sum strings.Builder
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			if dst != "" {
				return os.Mkdir(filepath.Join(dst, name), 0o700)
			}
			return nil
		case (name == "messages.db" || name == "messages.db-wal") && !d.Type().IsRegular():
			return fmt.Errorf("%s is not a regular file", name) // skipping it would lose commits
		case !d.Type().IsRegular() || skipOnMigrate[name] || strings.HasSuffix(name, ".tmp"):
			return nil // symlinks, FIFOs, sockets, locks and temp files stay behind
		}
		f, err := openRegular(root, name)
		if err != nil {
			return err
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil {
			return err
		}
		fmt.Fprintf(&sum, "%q %d %d\n", name, fi.Size(), fi.ModTime().UnixNano())
		if dst == "" {
			return nil
		}
		return copyFile(f, filepath.Join(dst, name), fi.Mode().Perm()&0o700|0o600)
	})
	return sum.String(), err
}

func copyFile(src *os.File, path string, perm fs.FileMode) error {
	out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, perm)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, src)
	return errors.Join(err, out.Sync(), out.Close())
}

// checkpointCopy folds the copied write-ahead log into the copied database
// and checks it, so a torn copy fails the migration. The old database is
// never opened: a checkpoint there would write to the old directory.
func checkpointCopy(path string) error {
	if fi, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil || !fi.Mode().IsRegular() {
		return errors.New("the copy is not a regular file") // never follow a link out of staging
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	var busy, logFrames, done int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done); err != nil || busy != 0 {
		return cmp.Or(err, errors.New("checkpoint did not complete"))
	}
	var check string
	if err := db.QueryRow("PRAGMA quick_check").Scan(&check); err != nil || check != "ok" {
		return cmp.Or(err, errors.New("integrity check: "+check))
	}
	return nil
}
