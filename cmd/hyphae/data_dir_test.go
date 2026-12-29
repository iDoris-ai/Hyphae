package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runScrubbed runs the binary the way Agent24's kernel will: only PATH, HOME,
// TMPDIR and LANG in the environment, and a working directory of its own.
func runScrubbed(t *testing.T, home, cwd string, args ...string) storageInfoCLIResult {
	t.Helper()
	cmd := exec.Command(hyphaeBinary, args...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + os.TempDir(), "LANG=C"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatalf("run hyphae: %v", err)
	}
	return storageInfoCLIResult{stdout: stdout.String(), stderr: stderr.String(), code: exitCode(err)}
}

func assertEmptyTree(t *testing.T, root string) {
	t.Helper()
	var written []string
	require.NoError(t, filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err == nil && path != root {
			written = append(written, path)
		}
		return err
	}))
	assert.Empty(t, written, "nothing may be written under %s when --data-dir is set", root)
}

// --data-dir moves every store out of HOME: the commands below must leave the
// HOME and the working directory untouched and write today's ~/.hyphae layout
// directly under the data directory.
func TestDataDirFlagKeepsHomeUntouched(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	data := filepath.Join(t.TempDir(), "state")
	run := func(args ...string) string {
		t.Helper()
		got := runScrubbed(t, home, cwd, args...)
		require.Equal(t, 0, got.code, "hyphae %s\nstdout: %s\nstderr: %s", strings.Join(args, " "), got.stdout, got.stderr)
		return got.stdout
	}

	created := run("--data-dir", data, "--json", "identity", "create", "--nickname", "alice")
	require.Contains(t, created, `"nickname":"alice"`)
	// The flag is global, so it also works after the subcommand name.
	assert.Contains(t, run("identity", "list", "--data-dir", data), "alice")
	run("--data-dir", data, "--json", "relay", "set", "--relay", "wss://relay.example.invalid")
	assert.Contains(t, run("--data-dir", data, "--json", "relay", "list"), "wss://relay.example.invalid")
	run("--data-dir", data, "storage", "migrate")
	run("--data-dir", data, "storage", "audit-log")

	var info struct {
		Data struct {
			Path   string `json:"path"`
			Exists bool   `json:"exists"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(run("--data-dir", data, "--json", "storage", "info")), &info))
	assert.Equal(t, filepath.Join(data, "messages.db"), info.Data.Path)
	assert.True(t, info.Data.Exists)

	for _, name := range []string{"keystore.json", "relays.json", "messages.db"} {
		assert.FileExists(t, filepath.Join(data, name))
	}
	assert.NoDirExists(t, filepath.Join(data, ".hyphae"), "no extra .hyphae level under --data-dir")
	st, err := os.Stat(data)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0700), st.Mode().Perm())

	assertEmptyTree(t, home)
	assertEmptyTree(t, cwd)
}

func TestDataDirFlagRejectsRelativePath(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	for _, dir := range []string{"relative/state", "", "./state"} {
		got := runScrubbed(t, home, cwd, "--json", "--data-dir", dir, "identity", "list")
		assert.Equal(t, 1, got.code, "dir %q: %s", dir, got.stderr)
		assert.Contains(t, got.stderr, `"user_error"`, "dir %q", dir)
		assert.True(t, strings.Contains(got.stderr, "absolute path"), "dir %q: %s", dir, got.stderr)
	}
	assertEmptyTree(t, home)
	assertEmptyTree(t, cwd)
}
