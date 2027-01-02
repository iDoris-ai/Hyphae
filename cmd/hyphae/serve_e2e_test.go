package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The Agent24 agreement, end to end with the real binary: the install
// directory is read-only and the environment holds only PATH, HOME, TMPDIR
// and LANG (plus the switch that keeps tests off the login keychain). One
// serve sends a message through POST /v1/messages over a local relay; a
// second serve, the receiver, stores it through its inbox loop and lists it
// on GET /v1/inbox. Both exit 0 on TERM, and nothing is written outside the
// two data directories.
func TestServeSendReceiveReadOnlyInstall(t *testing.T) {
	root := t.TempDir()
	install, home, tmp, cwd := filepath.Join(root, "install"), filepath.Join(root, "home"), filepath.Join(root, "tmp"), filepath.Join(root, "cwd")
	dataA, dataB := filepath.Join(root, "data-a"), filepath.Join(root, "data-b")
	for _, d := range []string{install, home, tmp, cwd, dataA, dataB} {
		require.NoError(t, os.MkdirAll(d, 0700))
	}
	bin, err := os.ReadFile(hyphaeBinary)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(install, "hyphae"), bin, 0555))
	require.NoError(t, os.Chmod(install, 0555)) // chmod a-w
	t.Cleanup(func() { _ = os.Chmod(install, 0700) })
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TMPDIR=" + tmp, "LANG=C", "HYPHAE_KEYCHAIN_DISABLE=1"}
	hyphae := func(data string, args ...string) *exec.Cmd {
		cmd := exec.Command(filepath.Join(install, "hyphae"), append([]string{"--json", "--data-dir", data}, args...)...)
		cmd.Dir, cmd.Env = cwd, env
		return cmd
	}
	cli := func(data string, args ...string) json.RawMessage {
		t.Helper()
		var stderr bytes.Buffer
		cmd := hyphae(data, args...)
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		require.NoError(t, err, stderr.String())
		return envelopeData(t, string(out))
	}

	// Without a keychain serve cannot create an encrypted keystore, so the
	// CLI makes plaintext ones, which serve unlocks without a password.
	relayURL := localRelay(t)
	var bob struct{ Npub string }
	cli(dataA, "identity", "create", "--nickname", "alice")
	require.NoError(t, json.Unmarshal(cli(dataB, "identity", "create", "--nickname", "bob"), &bob))
	cli(dataA, "relay", "set", "-r", relayURL)
	cli(dataB, "relay", "set", "-r", relayURL)

	serve := func(data string) (*exec.Cmd, int, *bytes.Buffer) {
		t.Helper()
		port := freePort(t)
		cmd := hyphae(data, "serve", "--port", fmt.Sprint(port), "--launch-secret-stdin")
		var stderr bytes.Buffer
		cmd.Stdin, cmd.Stderr = strings.NewReader("s3cret\n"), &stderr
		require.NoError(t, cmd.Start())
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		waitHealthy(t, port)
		waitUnlocked(t, port)
		return cmd, port, &stderr
	}
	sender, portA, stderrA := serve(dataA)
	code, body := servePortAPI(t, portA)("POST", "/v1/messages", fmt.Sprintf(`{"to":%q,"content":"hello bob"}`, bob.Npub))
	require.Equal(t, 200, code, body)
	assert.Contains(t, body, `"published_to":1`)

	// The receiver's first inbox scan runs as soon as it unlocks.
	receiver, portB, stderrB := serve(dataB)
	var page struct {
		Messages []struct {
			Seq       int64  `json:"seq"`
			Plaintext string `json:"plaintext"`
		} `json:"messages"`
		NextAfter int64 `json:"next_after"`
	}
	deadline := time.Now().Add(20 * time.Second)
	for len(page.Messages) == 0 && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		code, body = servePortAPI(t, portB)("GET", "/v1/inbox", "")
		require.Equal(t, 200, code, body)
		require.NoError(t, json.Unmarshal(envelopeData(t, body), &page))
	}
	require.Len(t, page.Messages, 1, "the receiver never stored the message")
	assert.Equal(t, "hello bob", page.Messages[0].Plaintext)
	assert.Equal(t, page.Messages[0].Seq, page.NextAfter)

	for _, c := range []struct {
		cmd    *exec.Cmd
		stderr *bytes.Buffer
	}{{sender, stderrA}, {receiver, stderrB}} {
		require.NoError(t, c.cmd.Process.Signal(syscall.SIGTERM))
		assert.Equal(t, 0, waitExit(t, c.cmd), c.stderr.String())
	}
	for _, d := range []string{home, tmp, cwd} {
		assertEmptyTree(t, d)
	}
	entries, err := os.ReadDir(install)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	assert.Equal(t, "hyphae", entries[0].Name())
	var outside []string
	require.NoError(t, filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == root {
			return err
		}
		if base := filepath.Base(path); d.IsDir() && path == filepath.Join(root, base) {
			return nil // the directories made above
		}
		for _, allowed := range []string{dataA, dataB} {
			if strings.HasPrefix(path, allowed+string(filepath.Separator)) {
				return nil
			}
		}
		if path != filepath.Join(install, "hyphae") {
			outside = append(outside, path)
		}
		return nil
	}))
	assert.Empty(t, outside)
}

// waitUnlocked waits for serve's background unlock.
func waitUnlocked(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port)); err == nil {
			b, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if strings.Contains(string(b), `"locked":false`) {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("serve on %d never unlocked", port)
}
