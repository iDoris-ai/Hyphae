package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// GET /v1/contract and the /v1/relays endpoints print the same data as the
// CLI's --json, against the real binary. No test here touches the network.
func TestServeRelayAndContractEndpointsMatchCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	run := func(args ...string) storageInfoCLIResult {
		return runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
	}
	cli := func(args ...string) string {
		got := run(args...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	client := &http.Client{Timeout: 10 * time.Second}
	api := func(method, path, body string) (int, string) {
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
	ok := func(method, path, body string) string {
		code, out := api(method, path, body)
		require.Equal(t, 200, code, out)
		return sortedData(t, out)
	}

	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(ok("GET", "/v1/contract", "")), &got))
	eps, _ := got["endpoints"].([]any)
	delete(got, "endpoints")
	assert.Contains(t, eps, map[string]any{"method": "PUT", "path": "/v1/relays"})
	assert.Contains(t, got["provides"], "message-in")
	b, _ := json.Marshal(got)
	assert.JSONEq(t, sortedData(t, cli("contract")), string(b))

	assert.Equal(t, sortedData(t, cli("relay", "list")), ok("GET", "/v1/relays", ""))
	set := ok("PUT", "/v1/relays", `{"relays":["ws://127.0.0.1:1","wss://one.example"]}`)
	assert.Equal(t, sortedData(t, cli("relay", "set", "-r", "ws://127.0.0.1:1", "-r", "wss://one.example")), set)
	assert.Equal(t, sortedData(t, cli("relay", "list")), ok("GET", "/v1/relays", ""))

	// Errors carry the CLI's error envelope; no url probes the first relay.
	for _, c := range []struct {
		method, path, body string
		status             int
		args               []string
	}{
		{"GET", "/v1/relays/info?timeout=2", "", 502, []string{"relay", "info", "--timeout", "2"}},
		{"GET", "/v1/relays/info?url=http://x.example", "", 400, []string{"relay", "info", "http://x.example"}},
		{"PUT", "/v1/relays", `{"relays":["https://x.example"]}`, 400, []string{"relay", "set", "-r", "https://x.example"}},
	} {
		code, out := api(c.method, c.path, c.body)
		assert.Equal(t, c.status, code, out)
		got := run(c.args...)
		assert.NotEqual(t, 0, got.code)
		assert.JSONEq(t, strings.TrimSpace(got.stderr), out, "%s %s", c.method, c.path)
	}
}
