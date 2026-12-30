package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sortedData decodes an envelope and returns its data re-encoded with list
// entries sorted by nickname (the keystore is a map, so order is random).
func sortedData(t *testing.T, envelope string) string {
	t.Helper()
	var env struct {
		OK   bool `json:"ok"`
		Data any  `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(envelope), &env), envelope)
	require.True(t, env.OK, envelope)
	if list, ok := env.Data.([]any); ok {
		sort.Slice(list, func(i, j int) bool {
			return list[i].(map[string]any)["nickname"].(string) < list[j].(map[string]any)["nickname"].(string)
		})
	}
	b, err := json.Marshal(env.Data)
	require.NoError(t, err)
	return string(b)
}

// The /v1 identity endpoints print the same data as the CLI's --json for the
// same state, against the real binary.
func TestServeIdentityEndpointsMatchCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	cli := func(args ...string) string {
		got := runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	// A keystore without a password needs no keychain, so serve unlocks it.
	cli("identity", "create", "--nickname", "alice")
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

	code, created := api("POST", "/v1/identities", `{"nickname":"bob"}`)
	require.Equal(t, 200, code, created)
	var bob struct{ Data struct{ Npub string } }
	require.NoError(t, json.Unmarshal([]byte(created), &bob))
	assert.JSONEq(t, fmt.Sprintf(`{"nickname":"bob","npub":%q,"default":false,"encrypted":false}`, bob.Data.Npub), sortedData(t, created))
	// Same keys and types as a CLI create.
	var cliCreated map[string]any
	require.NoError(t, json.Unmarshal([]byte(sortedData(t, cli("identity", "create", "--nickname", "carol"))), &cliCreated))
	cliCreated["nickname"], cliCreated["npub"] = "bob", bob.Data.Npub
	b, _ := json.Marshal(cliCreated)
	assert.JSONEq(t, string(b), sortedData(t, created))

	code, list := api("GET", "/v1/identities", "")
	require.Equal(t, 200, code, list)
	assert.Equal(t, sortedData(t, cli("identity", "list")), sortedData(t, list))

	code, used := api("POST", "/v1/identities/default", `{"nickname":"bob"}`)
	require.Equal(t, 200, code, used)
	assert.Equal(t, sortedData(t, cli("identity", "use", "--nickname", "bob")), sortedData(t, used))

	// Same message as the CLI; its user_error is 404 identity_not_found over HTTP.
	code, missing := api("POST", "/v1/identities/default", `{"nickname":"zed"}`)
	assert.Equal(t, 404, code)
	cliMissing := runScrubbed(t, t.TempDir(), data, "--json", "--data-dir", data, "identity", "use", "--nickname", "zed")
	assert.JSONEq(t, httpRemap(t, strings.TrimSpace(cliMissing.stderr), "user_error", "identity_not_found"), missing)
}
