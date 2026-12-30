package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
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
	// An unknown identity keeps the CLI's message; its user_error is 404
	// identity_not_found over HTTP.
	code, out = api("/v1/groups?identity=zed")
	assert.Equal(t, 404, code, out)
	got := run("groupchat", "list", "--identity", "zed")
	assert.JSONEq(t, httpRemap(t, strings.TrimSpace(got.stderr), "user_error", "identity_not_found"), out)
}

// skeleton keeps a JSON value's keys and types and drops its values, so the
// outputs of two writes with fresh ids compare as shapes.
func skeleton(t *testing.T, envelope string) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(envelope), &v), envelope)
	var walk func(any) any
	walk = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
			return x
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
			return x
		default:
			return fmt.Sprintf("%T", x)
		}
	}
	return walk(v)
}

// The /v1 group write endpoints answer with the CLI's --json shapes. Each
// write runs once through serve and once through the CLI on a twin group, so
// ids differ and the outputs compare as skeletons; errors compare exactly.
func TestServeGroupWriteEndpointsMatchCLI(t *testing.T) {
	data, port := dataDir(t), freePort(t)
	run := func(env []string, args ...string) storageInfoCLIResult {
		cmd := exec.Command(hyphaeBinary, append([]string{"--json", "--data-dir", data}, args...)...)
		cmd.Dir = data
		cmd.Env = append([]string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "LANG=C"}, env...)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return storageInfoCLIResult{stdout: stdout.String(), stderr: stderr.String(), code: exitCode(err)}
	}
	cli := func(args ...string) string {
		got := run(nil, args...)
		require.Equal(t, 0, got.code, got.stderr)
		return got.stdout
	}
	get := func(out, key string) string {
		var env struct{ Data map[string]any }
		require.NoError(t, json.Unmarshal([]byte(out), &env), out)
		return fmt.Sprint(env.Data[key])
	}
	cli("identity", "create", "--nickname", "alice")
	bob := get(cli("identity", "create", "--nickname", "bob"), "npub")
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	client := &http.Client{Timeout: 5 * time.Second}
	api := func(method, path, body string) (int, string) {
		req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer s3cret")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	ok := func(method, path, body string) string {
		code, out := api(method, path, body)
		require.Equal(t, 200, code, out)
		return out
	}
	inviteOf := func(gid string) string {
		var env struct {
			Data struct {
				Invites []struct {
					InviteID string `json:"invite_id"`
				}
			}
		}
		out := cli("groupchat", "invite", "list", "--group", gid)
		require.NoError(t, json.Unmarshal([]byte(out), &env), out)
		require.Len(t, env.Data.Invites, 1, out)
		return env.Data.Invites[0].InviteID
	}

	served := ok("POST", "/v1/groups", `{"name":"team","invitees":["`+bob+`"]}`)
	byCLI := cli("groupchat", "create", "--name", "team", "--invitee", bob)
	assert.Equal(t, skeleton(t, byCLI), skeleton(t, served))
	g1, g2 := get(served, "group_id"), get(byCLI, "group_id")

	served = ok("POST", "/v1/invites/"+inviteOf(g1)+"/accept", `{"identity":"bob"}`)
	byCLI = cli("groupchat", "accept", "--invite", inviteOf(g2), "--identity", "bob")
	assert.Equal(t, skeleton(t, byCLI), skeleton(t, served))
	assert.Equal(t, "active", get(served, "state"))

	served = ok("POST", "/v1/groups/"+g1+"/messages", `{"body":"hi","max_retries":3}`)
	byCLI = cli("groupchat", "send", "--group-id", g2, "--body", "hi", "--max-retries", "3")
	assert.Equal(t, skeleton(t, byCLI), skeleton(t, served))
	assert.Contains(t, served, `"queued":1,"failed":0`)

	// Retry needs a failed recipient; the CLI's test hook makes one per group.
	fail := []string{"HYPHAE_FAIL_GROUP_RECIPIENT=" + bob}
	l1, l2 := strings.Repeat("a1", 16), strings.Repeat("b2", 16)
	require.NotEqual(t, 0, run(fail, "groupchat", "send", "--group-id", g1, "--body", "x", "--logical-id", l1, "--max-retries", "1").code)
	require.NotEqual(t, 0, run(fail, "groupchat", "send", "--group-id", g2, "--body", "x", "--logical-id", l2, "--max-retries", "1").code)
	served = ok("POST", "/v1/groups/"+g1+"/retry", `{"logical_id":"`+l1+`","recipient":"`+bob+`"}`)
	byCLI = cli("groupchat", "retry", "--group-id", g2, "--logical-id", l2, "--recipient", bob)
	assert.Equal(t, skeleton(t, byCLI), skeleton(t, served))
	assert.Contains(t, served, `"queued":1`)

	// Errors carry the CLI's error envelope and status.
	other := strings.Repeat("ab", 16)
	for _, c := range []struct {
		path, body string
		status     int
		args       []string
	}{
		{"/v1/groups", `{"name":"t","invitees":["` + bob + `"],"identity":"zed"}`, 404, []string{"groupchat", "create", "--name", "t", "--invitee", bob, "--identity", "zed"}},
		{"/v1/groups", `{"name":"t","invitees":["npub1nope"]}`, 500, []string{"groupchat", "create", "--name", "t", "--invitee", "npub1nope"}},
		{"/v1/groups/" + other + "/messages", `{"body":"hi","logical_id":"` + other + `"}`, 400, []string{"groupchat", "send", "--group-id", other, "--body", "hi", "--logical-id", other}},
		{"/v1/groups/" + g1 + "/retry", `{"logical_id":"` + other + `"}`, 400, []string{"groupchat", "retry", "--group-id", g1, "--logical-id", other}},
		{"/v1/groups/" + g1 + "/retry", `{"logical_id":"` + l1 + `"}`, 500, []string{"groupchat", "retry", "--group-id", g1, "--logical-id", l1}},
		{"/v1/invites/" + other + "/accept", `{}`, 400, []string{"groupchat", "accept", "--invite", other}},
	} {
		code, out := api("POST", c.path, c.body)
		assert.Equal(t, c.status, code, out)
		got := run(nil, c.args...)
		assert.NotEqual(t, 0, got.code)
		want := strings.TrimSpace(got.stderr)
		if c.status == 404 { // unknown identity: same message, HTTP code identity_not_found
			want = httpRemap(t, want, "user_error", "identity_not_found")
		}
		assert.JSONEq(t, want, out, c.path)
	}
}
