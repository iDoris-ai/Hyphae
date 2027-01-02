package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// On its first start in Agent24's layout, serve copies the old comm Hyphae
// home: an encrypted keystore stays locked (no keychain item yet) but its
// identities are listed, and the old directory is untouched.
func TestServeMigratesAgent24HomeOnFirstStart(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "comm", "hyphae-home", ".hyphae")
	data := filepath.Join(root, "components", "hyphae", "data")
	require.NoError(t, os.MkdirAll(old, 0o700))
	require.NoError(t, os.MkdirAll(data, 0o700))
	got := cliStdin(t, old, "oldpw\n", "identity", "create", "--nickname", "alice", "--password-stdin")
	require.Equal(t, 0, got.code, got.stderr)
	oldList := cliStdin(t, old, "", "identity", "list").stdout
	before, err := os.ReadFile(filepath.Join(old, "keystore.json"))
	require.NoError(t, err)

	api := serveAPI(t, data)
	code, list := api("GET", "/v1/identities", "")
	require.Equal(t, 200, code, list)
	assert.JSONEq(t, strings.TrimSpace(oldList), list)

	_, health := api("GET", "/health", "")
	assert.Contains(t, health, `"locked":true`)
	// The migrated keystore needs its old password once (here the keychain is disabled).
	code, out := api("POST", "/v1/unlock", `{"password":"wrong"}`)
	assert.Equal(t, 401, code, out)

	after, err := os.ReadFile(filepath.Join(old, "keystore.json"))
	require.NoError(t, err)
	assert.Equal(t, before, after)
	_, err = os.Stat(filepath.Join(data, ".migrated-from-agent24"))
	assert.NoError(t, err)
}

// While the old daemon still holds its daemon.lock the migration waits: serve
// creates no keystore (else the next start would see a non-empty data
// directory and never migrate), and the next start migrates.
func TestServeMigrationWaitsForTheOldDaemon(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "comm", "hyphae-home", ".hyphae")
	data := filepath.Join(root, "components", "hyphae", "data")
	require.NoError(t, os.MkdirAll(old, 0o700))
	require.NoError(t, os.MkdirAll(data, 0o700))
	require.Equal(t, 0, cliStdin(t, old, "", "identity", "create", "--nickname", "alice").code)
	lock, err := os.OpenFile(filepath.Join(old, "daemon.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))

	port := freePort(t)
	cmd, stderr := startServe(t, data, port, nil)
	waitHealthy(t, port)
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	require.NoError(t, err)
	health, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Contains(t, string(health), `"locked":true`)
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/v1/unlock", port), strings.NewReader(`{"password":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	unlock, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, 423, resp.StatusCode, string(unlock))
	assert.Contains(t, string(unlock), "migration")
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, 0, waitExit(t, cmd))
	assert.Contains(t, stderr.String(), "first-start migration skipped")
	_, err = os.Stat(filepath.Join(data, "keystore.json"))
	assert.True(t, os.IsNotExist(err), "serve created a keystore while the migration was pending")

	lock.Close()
	api := serveAPI(t, data)
	code, list := api("GET", "/v1/identities", "")
	require.Equal(t, 200, code, list)
	assert.Contains(t, list, `"nickname":"alice"`)
}
