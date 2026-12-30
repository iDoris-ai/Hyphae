package serve

import (
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
)

// agent24Layout returns an empty <root>/components/hyphae/data holding only
// daemon.lock, and <root>/comm/hyphae-home/.hyphae with old data: files, a
// subdirectory, lock files, a symlink pointing out of the tree, and a
// messages.db whose last rows are still only in its write-ahead log (as a
// process that died without checkpointing leaves it).
func agent24Layout(t *testing.T) (data, old string) {
	t.Helper()
	root := t.TempDir()
	data = filepath.Join(root, "components", "hyphae", "data")
	old = filepath.Join(root, "comm", "hyphae-home", ".hyphae")
	for _, d := range []string{data, filepath.Join(old, "groups")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(data, "daemon.lock"):          "",
		filepath.Join(old, "keystore.json"):         `{"identities":{},"contacts":{}}`,
		filepath.Join(old, "relays.json"):           `{"relays":["ws://127.0.0.1:1"]}`,
		filepath.Join(old, "groups", "g.json"):      `{}`,
		filepath.Join(old, "daemon.lock"):           "",
		filepath.Join(old, "outbox.json.lock"):      "",
		filepath.Join(old, "keystore.json.123.tmp"): "partial",
	}
	for p, c := range files {
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	secret := filepath.Join(root, "secret.txt")
	_ = os.WriteFile(secret, []byte("outside"), 0o600)
	_ = os.Symlink(secret, filepath.Join(old, "link.json"))

	// Write rows with the checkpoint off and copy the files while the
	// connection is still open: the copy has the rows only in its -wal.
	live := filepath.Join(t.TempDir(), "messages.db")
	db, err := sql.Open("sqlite", live)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, q := range []string{"PRAGMA journal_mode=WAL", "PRAGMA wal_autocheckpoint=0", "CREATE TABLE m(x)", "INSERT INTO m VALUES (1),(2),(3)"} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(live + s)
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(old, "messages.db"+s), b, 0o600)
	}
	return data, old
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if p != dir {
			fi, _ := os.Lstat(p)
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel+" "+fi.Mode().String())
		}
		return nil
	})
	return out
}

func TestMigrateCopiesAgent24Home(t *testing.T) {
	data, old := agent24Layout(t)
	before := snapshot(t, old)
	if migrateLegacy(data) {
		t.Fatal("pending after a successful migration")
	}

	got := entries(t, data)
	want := []string{
		".migrated-from-agent24 -rw-------", "daemon.lock -rw-r--r--", "groups drwx------", "groups/g.json -rw-------",
		"keystore.json -rw-------", "messages.db -rw-------", "relays.json -rw-------",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("data dir = %q", got)
	}
	if snapshot(t, old) != before {
		t.Fatal("the old directory changed")
	}
	marker, _ := os.ReadFile(filepath.Join(data, migrateMarker))
	if !strings.Contains(string(marker), `"from":"`+old+`"`) {
		t.Fatalf("marker %s", marker)
	}
	// The rows that were only in the old -wal are in the copied database,
	// which no longer needs a -wal (the list above has none).
	db, err := sql.Open("sqlite", filepath.Join(data, "messages.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow("SELECT count(*) FROM m").Scan(&n); err != nil || n != 3 {
		t.Fatalf("rows = %d, %v", n, err)
	}

	// Only once: a second start leaves the data alone.
	_ = os.WriteFile(filepath.Join(old, "new.json"), nil, 0o600)
	migrateLegacy(data)
	if _, err := os.Lstat(filepath.Join(data, "new.json")); err == nil {
		t.Fatal("migrated twice")
	}
}

func TestMigrateSkips(t *testing.T) {
	onlyLock := []string{"daemon.lock -rw-r--r--"}
	pendingOnly := []string{".migrate-pending -rw-------", "daemon.lock -rw-r--r--"}
	t.Run("other path shape", func(t *testing.T) {
		data, _ := agent24Layout(t)
		other := filepath.Join(filepath.Dir(data), "state")
		_ = os.Rename(data, other)
		migrateLegacy(other)
		if got := entries(t, other); !slices.Equal(got, onlyLock) {
			t.Fatalf("%q", got)
		}
	})
	t.Run("no old data", func(t *testing.T) {
		data, old := agent24Layout(t)
		_ = os.RemoveAll(old)
		migrateLegacy(data)
		if got := entries(t, data); !slices.Equal(got, onlyLock) {
			t.Fatalf("%q", got)
		}
	})
	t.Run("data dir not empty", func(t *testing.T) {
		data, _ := agent24Layout(t)
		_ = os.WriteFile(filepath.Join(data, "keystore.json"), []byte("{}"), 0o600)
		migrateLegacy(data)
		if got := entries(t, data); len(got) != 2 {
			t.Fatalf("%q", got)
		}
	})
	// Leftover names alone never license deleting anything.
	t.Run("staging without the pending marker", func(t *testing.T) {
		data, _ := agent24Layout(t)
		_ = os.Mkdir(filepath.Join(data, migrateStaging), 0o700)
		_ = os.WriteFile(filepath.Join(data, "keystore.json"), []byte("{}"), 0o600)
		migrateLegacy(data)
		if got := entries(t, data); len(got) != 3 {
			t.Fatalf("%q", got)
		}
	})
	t.Run("pending marker outside Agent24's layout", func(t *testing.T) {
		data, _ := agent24Layout(t)
		other := filepath.Join(filepath.Dir(data), "state")
		_ = os.Rename(data, other)
		_ = os.WriteFile(filepath.Join(other, migratePending), nil, 0o600)
		_ = os.WriteFile(filepath.Join(other, "keystore.json"), []byte("{}"), 0o600)
		migrateLegacy(other)
		if got := entries(t, other); len(got) != 3 {
			t.Fatalf("%q", got)
		}
	})
	t.Run("old daemon running, then stopped", func(t *testing.T) {
		data, old := agent24Layout(t)
		f, _ := os.OpenFile(filepath.Join(old, "daemon.lock"), os.O_RDWR, 0)
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		if !migrateLegacy(data) {
			t.Fatal("not pending")
		}
		if got := entries(t, data); !slices.Equal(got, pendingOnly) {
			t.Fatalf("%q", got)
		}
		// What was written while pending (here a keystore a CLI command
		// created) is moved aside before the retry, never deleted.
		_ = os.WriteFile(filepath.Join(data, "keystore.json"), []byte("cli"), 0o600)
		f.Close()
		migrateLegacy(data)
		if _, err := os.Stat(filepath.Join(data, migrateMarker)); err != nil {
			t.Fatal("not migrated after the old daemon stopped")
		}
		kept, _ := filepath.Glob(filepath.Join(data, migrateDiscarded, "*", "keystore.json"))
		if len(kept) != 1 {
			t.Fatalf("pending-time keystore not kept: %q", kept)
		}
		if b, _ := os.ReadFile(kept[0]); string(b) != "cli" {
			t.Fatalf("kept keystore = %q", b)
		}
	})
}

func TestMigrateFailureLeavesDataEmpty(t *testing.T) {
	data, old := agent24Layout(t)
	unreadable := filepath.Join(old, "relays.json")
	_ = os.Chmod(unreadable, 0)
	defer os.Chmod(unreadable, 0o600)
	pendingOnly := []string{".migrate-pending -rw-------", "daemon.lock -rw-r--r--"}
	if !migrateLegacy(data) {
		t.Fatal("not pending")
	}
	if got := entries(t, data); !slices.Equal(got, pendingOnly) {
		t.Fatalf("%q", got)
	}

	// A torn database fails the integrity check and rolls back too.
	_ = os.Chmod(unreadable, 0o600)
	_ = os.Remove(filepath.Join(old, "messages.db-wal"))
	_ = os.WriteFile(filepath.Join(old, "messages.db"), append([]byte("SQLite format 3\x00"), make([]byte, 600)...), 0o600)
	migrateLegacy(data)
	if got := entries(t, data); !slices.Equal(got, pendingOnly) {
		t.Fatalf("%q", got)
	}
}

// A migration killed after moving some entries but before the marker is
// redone from scratch on the next start.
func TestMigrateRedoesAnInterruptedRun(t *testing.T) {
	data, _ := agent24Layout(t)
	_ = os.WriteFile(filepath.Join(data, migratePending), nil, 0o600)
	_ = os.Mkdir(filepath.Join(data, migrateStaging), 0o700)
	_ = os.WriteFile(filepath.Join(data, "keystore.json"), []byte("stale"), 0o600)
	migrateLegacy(data)
	ks, _ := os.ReadFile(filepath.Join(data, "keystore.json"))
	if string(ks) != `{"identities":{},"contacts":{}}` {
		t.Fatalf("keystore = %s", ks)
	}
	for _, n := range []string{migrateStaging, migratePending} {
		if _, err := os.Stat(filepath.Join(data, n)); err == nil {
			t.Fatalf("%s left behind", n)
		}
	}
}

// An unreadable data directory is an error, never a license to clear it.
func TestMigrateReadErrorClearsNothing(t *testing.T) {
	data, _ := agent24Layout(t)
	_ = os.WriteFile(filepath.Join(data, "keystore.json"), []byte("{}"), 0o600)
	_ = os.Chmod(data, 0o300)
	pending := migrateLegacy(data)
	_ = os.Chmod(data, 0o700)
	if pending || len(entries(t, data)) != 2 {
		t.Fatalf("pending=%v %q", pending, entries(t, data))
	}
}

// Old data that can never migrate (a symlink here) leaves no pending marker,
// so serve starts fresh; a symlinked -wal fails and stays pending.
func TestMigratePermanentAndWALErrors(t *testing.T) {
	data, old := agent24Layout(t)
	moved := old + ".real"
	_ = os.Rename(old, moved)
	_ = os.Symlink(moved, old)
	if migrateLegacy(data) {
		t.Fatal("pending for old data that is a symlink")
	}
	if got := entries(t, data); !slices.Equal(got, []string{"daemon.lock -rw-r--r--"}) {
		t.Fatalf("%q", got)
	}

	data, old = agent24Layout(t)
	wal := filepath.Join(old, "messages.db-wal")
	_ = os.Rename(wal, wal+".real")
	_ = os.Symlink(wal+".real", wal)
	if !migrateLegacy(data) {
		t.Fatal("a symlinked -wal must fail the migration")
	}
}

// While a migration is pending, /v1/unlock answers 423 with the reason, not
// 401 (there is no keystore to check a password against yet).
func TestUnlockWhileMigrationPending(t *testing.T) {
	useDataDir(t)
	v := newVault(newFakeKeychain(), "acct")
	v.pending, v.reason = true, "the first-start migration of the old data is pending"
	rec, body := post(t, newHandler(4321, "s3cret", "dev", v), `{"password":"pw"}`)
	if rec.Code != 423 || !strings.Contains(body, `"keystore_locked"`) || !strings.Contains(body, "migration") {
		t.Fatalf("%d %s", rec.Code, body)
	}
}
