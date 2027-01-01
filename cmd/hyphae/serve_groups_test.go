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

// The /v1 group read endpoints print the same data as the CLI's --json for
// the same state, against the real binary. The group is made through the CLI:
// alice invites bob, both local, so it turns active without a relay.
func TestServeGroupReadEndpointsMatchCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	run := func(args ...string) storageInfoCLIResult {
		return runScrubbed(t, t.TempDir(), data, append([]string{"--json", "--data-dir", data}, args...)...)
	}
	cli := func(args ...string) string {
		got := run(args...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	field := func(out string, path ...string) string {
		var v any
		require.NoError(t, json.Unmarshal([]byte(out), &v), out)
		for _, p := range path {
			switch x := v.(type) {
			case map[string]any:
				v = x[p]
			case []any:
				v = x[0]
			}
		}
		return fmt.Sprint(v)
	}
	cli("identity", "create", "--nickname", "alice")
	bob := field(cli("identity", "create", "--nickname", "bob"), "data", "npub")
	gid := field(cli("groupchat", "create", "--name", "team", "--invitee", bob, "--identity", "alice"), "data", "group_id")
	invite := field(cli("groupchat", "invite", "list", "--group", gid, "--identity", "alice"), "data", "invites", "0", "invite_id")
	cli("groupchat", "accept", "--invite", invite, "--identity", "bob")
	logical := field(cli("groupchat", "send", "--group-id", gid, "--body", "hi", "--identity", "alice"), "data", "logical_id")

	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	client := &http.Client{Timeout: 5 * time.Second}
	api := func(path string) (int, string) {
		req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d%s", port, path), nil)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer s3cret")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	g := "/v1/groups/" + gid
	for _, as := range []string{"", "alice", "bob"} {
		q, flags := "?identity="+as, []string{"--identity", as}
		for _, c := range []struct {
			path string
			args []string
		}{
			{"/v1/groups" + q, []string{"groupchat", "list"}},
			{g + "/members" + q, []string{"groupchat", "members", "--group-id", gid}},
			{g + "/invites" + q, []string{"groupchat", "invite", "list", "--group", gid}},
			{g + "/history" + q, []string{"groupchat", "history", "--group-id", gid}},
			{g + "/history" + q + "&limit=1", []string{"groupchat", "history", "--group-id", gid, "--limit", "1"}},
		} {
			code, out := api(c.path)
			require.Equal(t, 200, code, out)
			assert.Equal(t, sortedData(t, cli(append(c.args, flags...)...)), sortedData(t, out), c.path)
		}
	}
	_, out := api(g + "/history?identity=alice")
	assert.Contains(t, out, `"plaintext":"hi"`)
	code, out := api(g + "/status?logical_id=" + logical)
	require.Equal(t, 200, code, out)
	assert.Equal(t, sortedData(t, cli("groupchat", "status", "--group-id", gid, "--logical-id", logical)), sortedData(t, out))
	assert.Contains(t, out, `"queued":1`)

	// Errors carry the CLI's error envelope.
	other := strings.Repeat("ab", 16)
	for _, c := range []struct {
		path string
		args []string
	}{
		{"/v1/groups?identity=zed", []string{"groupchat", "list", "--identity", "zed"}},
		{"/v1/groups/" + other + "/members", []string{"groupchat", "members", "--group-id", other}},
		{"/v1/groups/nothex/invites", []string{"groupchat", "invite", "list", "--group", "nothex"}},
		{g + "/history?limit=0", []string{"groupchat", "history", "--group-id", gid, "--limit", "0"}},
		{g + "/history?before_id=" + other, []string{"groupchat", "history", "--group-id", gid, "--before-id", other}},
		{g + "/history?before_id=" + other + "&after_id=" + other, []string{"groupchat", "history", "--group-id", gid, "--before-id", other, "--after-id", other}},
		{g + "/status?logical_id=nothex", []string{"groupchat", "status", "--group-id", gid, "--logical-id", "nothex"}},
		{g + "/status?logical_id=" + other, []string{"groupchat", "status", "--group-id", gid, "--logical-id", other}},
	} {
		code, out := api(c.path)
		assert.Equal(t, 400, code, out)
		got := run(c.args...)
		assert.NotEqual(t, 0, got.code)
		assert.JSONEq(t, strings.TrimSpace(got.stderr), out, c.path)
	}
}
