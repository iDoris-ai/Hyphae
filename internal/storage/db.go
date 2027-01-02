package storage

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/pkg/types"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// DB is the global database instance
var DB *sql.DB

// GetDBPath returns the path to the SQLite database
func GetDBPath() (string, error) {
	path, err := identity.EnsureKeyStore()
	if err != nil {
		return "", fmt.Errorf("failed to ensure keystore directory: %w", err)
	}
	return filepath.Join(path, "messages.db"), nil
}

// OpenDB opens and initializes a newly owned SQLite database handle.
// The returned handle is independent of the package-level DB singleton.
func OpenDB() (*sql.DB, error) {
	dbPath, err := GetDBPath()
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Test connection
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to ping database: %w", err)
	}

	// Enable WAL mode for better concurrency
	if err := enableWAL(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to enable WAL mode: %w", err)
	}

	// Run migrations
	if err := migrate(db); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("failed to migrate database: %w", err)
	}

	return db, nil
}

// enableWAL switches the database file to WAL; the mode persists in the file.
// The switch needs an exclusive lock, and SQLite answers SQLITE_BUSY without
// waiting for busy_timeout while another connection holds a lock it must
// upgrade past (several handles opening a new database at once), so a busy
// switch is retried for up to walWait.
func enableWAL(db *sql.DB) error {
	deadline := time.Now().Add(walWait)
	for {
		_, err := db.Exec("PRAGMA journal_mode = WAL")
		var se *sqlite.Error
		if err == nil || !errors.As(err, &se) || se.Code()&0xff != sqlite3.SQLITE_BUSY || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var walWait = 5 * time.Second

// InitDB initializes the SQLite database and assigns it to the legacy singleton.
func InitDB() (*sql.DB, error) {
	db, err := OpenDB()
	if err != nil {
		return nil, err
	}
	DB = db
	return db, nil
}

// sqliteDSN encodes the database path as a file URL and configures settings
// that SQLite applies independently to every connection opened by database/sql.
func sqliteDSN(dbPath string) string {
	u := &url.URL{Scheme: "file", Path: filepath.ToSlash(dbPath)}
	query := url.Values{}
	query.Add("_pragma", "busy_timeout(5000)")
	query.Add("_pragma", "foreign_keys(ON)")
	query.Add("_pragma", "synchronous(NORMAL)")
	u.RawQuery = query.Encode()
	return u.String()
}

// CloseDB closes the database connection
func CloseDB() error {
	if DB != nil {
		return DB.Close()
	}
	return nil
}

// migrate runs database migrations
func migrate(db *sql.DB) error {
	// Create messages table
	_, err := db.Exec(`
		CREATE TABLE IF NOT EXISTS messages (
			id TEXT PRIMARY KEY,
			event_id TEXT UNIQUE,
			sender_npub TEXT NOT NULL,
			recipient_npub TEXT NOT NULL,
			content TEXT,
			plaintext TEXT,
			created_at INTEGER NOT NULL,
			received_at INTEGER NOT NULL,
			is_encrypted BOOLEAN DEFAULT 0,
			is_incoming BOOLEAN DEFAULT 0,
			relay TEXT,
			kind INTEGER DEFAULT 30078
		)
	`)
	if err != nil {
		return fmt.Errorf("failed to create messages table: %w", err)
	}

	// Create indexes
	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_messages_sender ON messages(sender_npub)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_recipient ON messages(recipient_npub)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at DESC)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_conversation ON messages(sender_npub, recipient_npub, created_at DESC)`,
	}

	for _, idx := range indexes {
		if _, err := db.Exec(idx); err != nil {
			return fmt.Errorf("failed to create index: %w", err)
		}
	}

	if err := migrateRelations(db); err != nil {
		return err
	}
	return migrateCardSetting(db)
}

// MigrateFromJSON migrates existing JSON data to SQLite
func MigrateFromJSON(db *sql.DB) error {
	jsonPath := filepath.Join(identity.GetKeyStorePath(), "messages.json")

	// Check if JSON file exists
	if _, err := os.Stat(jsonPath); os.IsNotExist(err) {
		return nil // No migration needed
	}

	// Read JSON file
	data, err := os.ReadFile(jsonPath)
	if err != nil {
		return fmt.Errorf("failed to read JSON file: %w", err)
	}

	// If empty or invalid, skip
	if len(data) < 10 {
		return nil
	}

	// Parse JSON
	var ms types.MessageStore
	if err := json.Unmarshal(data, &ms); err != nil {
		return fmt.Errorf("failed to parse JSON file: %w", err)
	}

	// Insert messages into SQLite within a transaction
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("failed to begin migration transaction: %w", err)
	}

	store := NewMessageStore(tx)
	for i, msg := range ms.Messages {
		// Set defaults for legacy messages that may be missing fields
		if msg.ReceivedAt == 0 {
			msg.ReceivedAt = time.Now().Unix()
		}
		if msg.ID == "" {
			// The index is part of the id because CreatedAt alone is not
			// unique: it has one-second resolution, so two legacy messages
			// sent in the same second collided and only one of them survived
			// the migration. The index makes each synthesised id distinct, so
			// both rows now migrate.
			msg.ID = fmt.Sprintf("legacy-%d-%d", msg.CreatedAt, i)
		}
		if err := store.StoreMessage(&msg); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("failed to store migrated message %s: %w", msg.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit migration transaction: %w", err)
	}

	// Rename the file as backup after successful migration
	backupPath := jsonPath + ".backup"
	if err := os.Rename(jsonPath, backupPath); err != nil {
		return fmt.Errorf("failed to backup JSON file: %w", err)
	}

	return nil
}
