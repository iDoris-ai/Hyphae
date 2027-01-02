package main

import (
	"bytes"
	"fmt"
	"io"
	"net"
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

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startServe launches `hyphae serve` with a scrubbed env, like Agent24 does.
func startServe(t *testing.T, data string, port int, stdin io.Reader, extra ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	args := append([]string{"--json", "serve", "--port", fmt.Sprint(port), "--data-dir", data}, extra...)
	cmd := exec.Command(hyphaeBinary, args...)
	cmd.Dir = data
	// HYPHAE_KEYCHAIN_DISABLE keeps tests off the user's login keychain.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "LANG=C", "HYPHAE_KEYCHAIN_DISABLE=1"}
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	require.NoError(t, cmd.Start())
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd, &stderr
}

func waitHealthy(t *testing.T, port int) {
	t.Helper()
	url := fmt.Sprintf("http://127.0.0.1:%d/health", port)
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := client.Get(url); err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("serve on %d never became healthy", port)
}

func waitExit(t *testing.T, cmd *exec.Cmd) int {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return exitCode(err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not exit")
		return -1
	}
}

// dataDir is a fresh data directory whose relay list is a closed local port,
// so serve's inbox and outbox loops never reach the network.
func dataDir(t *testing.T) string {
	d := filepath.Join(t.TempDir(), "state")
	require.NoError(t, os.MkdirAll(d, 0700))
	require.NoError(t, os.WriteFile(filepath.Join(d, "relays.json"), []byte(`{"version":1,"relays":["ws://127.0.0.1:1"]}`), 0600))
	return d
}

func TestServeSecondInstanceWriteConflictAndTERM(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	first, stderr := startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)

	status := func(path, host string) int {
		req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		if host != "" {
			req.Host = host
		}
		resp, err := (&http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
		require.NoError(t, err)
		resp.Body.Close()
		return resp.StatusCode
	}
	assert.Equal(t, 401, status("/v1/x", ""))
	assert.Equal(t, http.StatusMisdirectedRequest, status("/health", fmt.Sprintf("rebind.example:%d", port)))
	assert.Equal(t, 200, status("/health", fmt.Sprintf("localhost:%d", port)))
	// "OPTIONS *" must reach the handler, not net/http's built-in 200.
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 2*time.Second)
	require.NoError(t, err)
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, err = fmt.Fprintf(conn, "OPTIONS * HTTP/1.1\r\nHost: 127.0.0.1:%d\r\nConnection: close\r\n\r\n", port)
	require.NoError(t, err)
	raw, _ := io.ReadAll(conn)
	conn.Close()
	assert.True(t, strings.HasPrefix(string(raw), "HTTP/1.1 421"), "%s", raw)
	assert.Contains(t, string(raw), `"ok":false`)

	got := runScrubbed(t, t.TempDir(), data, "--json", "serve", "--port", fmt.Sprint(freePort(t)), "--data-dir", data)
	assert.Equal(t, 5, got.code, got.stderr)
	assert.Contains(t, got.stderr, `"write_conflict"`)

	require.NoError(t, first.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, 0, waitExit(t, first), stderr.String())

	// The lock is released: a new serve on the same data dir starts.
	second, _ := startServe(t, data, port, nil)
	waitHealthy(t, port)
	require.NoError(t, second.Process.Signal(syscall.SIGINT))
	assert.Equal(t, 0, waitExit(t, second))
}

func TestServeRejectsBadArgs(t *testing.T) {
	data := dataDir(t)
	port := fmt.Sprint(freePort(t))
	cases := map[string][]string{
		"no data-dir":  {"--json", "serve", "--port", port},
		"no port":      {"--json", "serve", "--data-dir", data},
		"port 0":       {"--json", "serve", "--port", "0", "--data-dir", data},
		"port too big": {"--json", "serve", "--port", "65536", "--data-dir", data},
	}
	for name, args := range cases {
		home := t.TempDir()
		got := runScrubbed(t, home, data, args...)
		assert.Equal(t, 1, got.code, "%s: %s", name, got.stderr)
		assert.Contains(t, got.stderr, `"user_error"`, name)
		assertEmptyTree(t, home)
	}
	assert.NoFileExists(t, filepath.Join(data, "daemon.lock"), "bad args must fail before taking the lock")
}

func TestServeLaunchSecretStdinRejected(t *testing.T) {
	data := dataDir(t)
	for name, in := range map[string]string{"empty line": "\n", "eof": "", "too long": strings.Repeat("x", 4097) + "\n"} {
		cmd, stderr := startServe(t, data, freePort(t), strings.NewReader(in), "--launch-secret-stdin")
		assert.Equal(t, 1, waitExit(t, cmd), "%s: %s", name, stderr.String())
		assert.Contains(t, stderr.String(), "launch secret", name)
	}
}

func TestServePortBusy(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	data := dataDir(t)
	got := runScrubbed(t, t.TempDir(), data, "--json", "serve", "--port", fmt.Sprint(port), "--data-dir", data)
	assert.Equal(t, 2, got.code, got.stderr)
	assert.Contains(t, got.stderr, `"network_error"`)
	assert.Contains(t, got.stderr, "already in use")
}

// TERM while serve waits for the launch secret is a clean stop, before the lock.
func TestServeTERMDuringSecretWait(t *testing.T) {
	data := dataDir(t)
	// An *os.File stdin goes straight to the child, so Wait does not block on
	// a copy goroutine the way an io.Pipe would.
	pr, pw, err := os.Pipe()
	require.NoError(t, err)
	defer pw.Close()
	defer pr.Close()
	cmd, stderr := startServe(t, data, freePort(t), pr, "--launch-secret-stdin")
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, 0, waitExit(t, cmd), stderr.String())
	assert.NoFileExists(t, filepath.Join(data, "daemon.lock"))
}

// Without --launch-secret-stdin, serve never reads stdin: the shared file
// offset of an inherited stdin file stays at 0.
func TestServeLeavesStdinUnread(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	in := filepath.Join(t.TempDir(), "stdin")
	require.NoError(t, os.WriteFile(in, []byte("not-a-secret\n"), 0600))
	f, err := os.Open(in)
	require.NoError(t, err)
	defer f.Close()
	cmd, _ := startServe(t, data, port, f)
	waitHealthy(t, port)
	require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
	assert.Equal(t, 0, waitExit(t, cmd))
	off, err := f.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	assert.Equal(t, int64(0), off)
}
