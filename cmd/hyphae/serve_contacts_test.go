package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
)

// The /v1 contact endpoints print the same data as the CLI's --json, against
// the real binary. Each serve write is undone and redone through the CLI, so
// both outputs describe the same state transition and must be equal.
func TestServeContactEndpointsMatchCLI(t *testing.T) {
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
	bob := common.EncodeNpub(nostr.Generate().Public())
	carol := common.EncodeNpub(nostr.Generate().Public())
	cli("contact", "add", "--nickname", "carol", "--npub", carol, "--role", "agent")
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	client := &http.Client{Timeout: 5 * time.Second}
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

	added := ok("POST", "/v1/contacts", fmt.Sprintf(`{"nickname":"bob","npub":%q}`, bob))
	cli("contact", "remove", "bob")
	assert.Equal(t, sortedData(t, cli("contact", "add", "--nickname", "bob", "--npub", bob)), added)

	assert.Equal(t, sortedData(t, cli("contact", "list")), ok("GET", "/v1/contacts", ""))

	renamed := ok("PATCH", "/v1/contacts/bob", `{"nickname":"robert"}`)
	cli("contact", "rename", "robert", "bob")
	assert.Equal(t, sortedData(t, cli("contact", "rename", "bob", "robert")), renamed)

	removed := ok("DELETE", "/v1/contacts/"+bob, "")
	cli("contact", "add", "--nickname", "robert", "--npub", bob)
	assert.Equal(t, sortedData(t, cli("contact", "remove", bob)), removed)

	// Errors carry the CLI's error envelope.
	for _, c := range []struct {
		method, path, body string
		status             int
		args               []string
	}{
		{"PATCH", "/v1/contacts/zed", `{"nickname":"z"}`, 400, []string{"contact", "rename", "zed", "z"}},
		{"DELETE", "/v1/contacts/zed", "", 400, []string{"contact", "remove", "zed"}},
		{"POST", "/v1/contacts", `{"nickname":"carol","npub":"` + bob + `"}`, 500, []string{"contact", "add", "--nickname", "carol", "--npub", bob}},
		{"POST", "/v1/contacts", `{"nickname":"x","npub":"` + bob + `","role":"robot"}`, 400, []string{"contact", "add", "--nickname", "x", "--npub", bob, "--role", "robot"}},
	} {
		code, out := api(c.method, c.path, c.body)
		assert.Equal(t, c.status, code, out)
		got := run(c.args...)
		assert.NotEqual(t, 0, got.code)
		assert.JSONEq(t, strings.TrimSpace(got.stderr), out, "%s %s", c.method, c.path)
	}
}
