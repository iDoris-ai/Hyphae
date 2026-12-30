package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/iDoris-ai/hyphae/internal/relay"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// localRelay runs an in-process relay and returns its ws:// URL.
func localRelay(t *testing.T) string {
	t.Helper()
	handler, cleanup, err := relay.New(relay.Config{DataDir: t.TempDir()})
	require.NoError(t, err)
	srv := httptest.NewServer(handler)
	t.Cleanup(func() { srv.Close(); cleanup() })
	return "ws" + strings.TrimPrefix(srv.URL, "http")
}

// serveAPI calls serve on port with the bearer secret s3cret.
func servePortAPI(t *testing.T, port int) func(method, path, body string) (int, string) {
	client := &http.Client{Timeout: 15 * time.Second}
	return func(method, path, body string) (int, string) {
		t.Helper()
		req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer s3cret")
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
}

func envelopeData(t *testing.T, envelope string) json.RawMessage {
	t.Helper()
	var env struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(envelope), &env), envelope)
	require.True(t, env.OK, envelope)
	return env.Data
}

// GET /v1/inbox and /v1/history/conversation print what `history inbox` and
// `history conversation` print for the same messages; the inbox adds seq and
// next_after and lists oldest first.
func TestServeHistoryEndpointsMatchCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	cli := func(args ...string) string {
		got := runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	cli("identity", "create", "--nickname", "alice")
	cli("identity", "create", "--nickname", "bob")
	cli("relay", "set", "-r", localRelay(t))
	for _, text := range []string{"first", "second"} {
		cli("agent", "msg", "--from", "alice", "--to", "bob", "--content", text)
	}
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	api := servePortAPI(t, port)

	code, body := api("GET", "/v1/history/conversation?with=bob&identity=alice", "")
	require.Equal(t, 200, code, body)
	assert.JSONEq(t, string(envelopeData(t, cli("history", "conversation", "--with", "bob", "--as", "alice"))), string(envelopeData(t, body)))

	code, body = api("GET", "/v1/inbox?identity=bob", "")
	require.Equal(t, 200, code, body)
	var page struct {
		Messages  []map[string]any `json:"messages"`
		NextAfter float64          `json:"next_after"`
	}
	require.NoError(t, json.Unmarshal(envelopeData(t, body), &page))
	var want []map[string]any
	require.NoError(t, json.Unmarshal(envelopeData(t, cli("history", "inbox", "--as", "bob")), &want))
	require.Len(t, page.Messages, 2)
	require.Len(t, want, 2)
	assert.Equal(t, page.Messages[1]["seq"], page.NextAfter)
	byID := map[any]map[string]any{want[0]["id"]: want[0], want[1]["id"]: want[1]}
	for _, m := range page.Messages {
		assert.Greater(t, m["seq"], 0.0)
		delete(m, "seq")
		assert.Equal(t, byID[m["id"]], m) // the CLI orders by created_at, which may tie
	}
	assert.Equal(t, "first", page.Messages[0]["plaintext"])
	assert.Equal(t, "second", page.Messages[1]["plaintext"])

	code, body = api("GET", fmt.Sprintf("/v1/inbox?identity=bob&after=%d", int64(page.NextAfter)), "")
	require.Equal(t, 200, code, body)
	assert.JSONEq(t, fmt.Sprintf(`{"messages":[],"next_after":%d}`, int64(page.NextAfter)), string(envelopeData(t, body)))

	// An unknown identity keeps the CLI's message; its other_error is 404
	// identity_not_found over HTTP.
	code, body = api("GET", "/v1/inbox?identity=nobody", "")
	assert.Equal(t, 404, code)
	got := runScrubbed(t, t.TempDir(), data, "--json", "--data-dir", data, "history", "inbox", "--as", "nobody")
	assert.JSONEq(t, httpRemap(t, strings.TrimSpace(got.stderr), "other_error", "identity_not_found"), body)
}

// POST /v1/messages answers like `agent msg --json`, errors included.
func TestServeSendMatchesCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	run := func(args ...string) storageInfoCLIResult {
		return runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
	}
	cli := func(args ...string) string {
		got := run(args...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	cli("identity", "create", "--nickname", "alice")
	cli("identity", "create", "--nickname", "bob")
	cli("relay", "set", "-r", localRelay(t))
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	api := servePortAPI(t, port)

	sameButID := func(cliOut, httpOut string) {
		t.Helper()
		var a, b map[string]any
		require.NoError(t, json.Unmarshal(envelopeData(t, cliOut), &a))
		require.NoError(t, json.Unmarshal(envelopeData(t, httpOut), &b))
		assert.Len(t, b["event_id"], 64)
		a["event_id"] = b["event_id"]
		assert.Equal(t, a, b)
	}
	code, body := api("POST", "/v1/messages", `{"to":"bob","content":"hi","identity":"alice"}`)
	require.Equal(t, 200, code, body)
	sameButID(cli("agent", "msg", "--from", "alice", "--to", "bob", "--content", "hi"), body)
	code, body = api("POST", "/v1/messages", `{"to":"bob","content":"hi","encrypt":false}`)
	require.Equal(t, 200, code, body)
	sameButID(cli("agent", "msg", "--to", "bob", "--content", "hi", "--encrypt=false"), body)

	code, body = api("POST", "/v1/messages", `{"to":"nobody","content":"hi"}`)
	assert.Equal(t, 400, code)
	got := run("agent", "msg", "--to", "nobody", "--content", "hi")
	assert.NotEqual(t, 0, got.code)
	assert.JSONEq(t, strings.TrimSpace(got.stderr), body)
}

// GET and DELETE /v1/outbox answer like `storage outbox list|clear --json`.
// The keystore is encrypted and serve has no keychain, so it stays locked:
// the outbox needs no key.
func TestServeOutboxMatchesCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	run := func(args ...string) storageInfoCLIResult {
		return runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
	}
	cli := func(args ...string) string {
		got := run(args...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	withPassword := func(args ...string) string {
		cmd := exec.Command(hyphaeBinary, append([]string{"--json", "--data-dir", data}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "LANG=C"}
		cmd.Stdin = strings.NewReader("pw\n")
		out, err := cmd.Output()
		require.NoError(t, err)
		return string(out)
	}
	withPassword("identity", "create", "--nickname", "alice", "--password-stdin")
	cli("relay", "set", "-r", "ws://127.0.0.1:1") // nothing listens: the send stays queued
	assert.Contains(t, withPassword("agent", "msg", "--to", "alice", "--content", "hi", "--password-stdin"), `"queued_for_retry":true`)
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/health", port))
	require.NoError(t, err)
	health, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	require.Contains(t, string(health), `"locked":true`)
	api := servePortAPI(t, port)
	same := func(method, path string, args ...string) {
		t.Helper()
		code, body := api(method, path, "")
		require.Equal(t, 200, code, body)
		assert.JSONEq(t, strings.TrimSpace(cli(args...)), body, "%s %s", method, path)
	}
	same("GET", "/v1/outbox", "storage", "outbox", "list")
	same("GET", "/v1/outbox?failed_only=true", "storage", "outbox", "list", "--failed-only")
	same("DELETE", "/v1/outbox?failed=true&min_failures=100", "storage", "outbox", "clear", "--failed", "--yes", "--min-failures", "100")

	// A retry to the dead relay stays queued, over HTTP as in the CLI.
	var queued []struct{ ID string }
	require.NoError(t, json.Unmarshal(envelopeData(t, cli("storage", "outbox", "list")), &queued))
	require.Len(t, queued, 1)
	same("POST", "/v1/outbox/"+queued[0].ID+"/retry", "storage", "outbox", "retry", "--id", queued[0].ID)
	missing := strings.Repeat("0", 64)
	code, body := api("POST", "/v1/outbox/"+missing+"/retry", "")
	assert.Equal(t, 400, code, body)
	got := run("storage", "outbox", "retry", "--id", missing)
	assert.NotEqual(t, 0, got.code)
	assert.JSONEq(t, strings.TrimSpace(got.stderr), body)

	code, body = api("DELETE", "/v1/outbox?failed=true&min_failures=1", "")
	require.Equal(t, 200, code, body)
	assert.JSONEq(t, `{"removed":1,"remaining":0}`, string(envelopeData(t, body)))
	same("GET", "/v1/outbox", "storage", "outbox", "list")
}
