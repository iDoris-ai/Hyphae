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

// cliStdin runs the real binary with --json against data, feeding stdin.
func cliStdin(t *testing.T, data, stdin string, args ...string) storageInfoCLIResult {
	t.Helper()
	cmd := exec.Command(hyphaeBinary, append([]string{"--json", "--data-dir", data}, args...)...)
	cmd.Dir = data
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), "TMPDIR=" + os.TempDir(), "LANG=C"}
	cmd.Stdin = strings.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatalf("run hyphae: %v", err)
	}
	return storageInfoCLIResult{stdout: stdout.String(), stderr: stderr.String(), code: exitCode(err)}
}

// serveAPI starts serve on data and returns a caller for its /v1 endpoints.
func serveAPI(t *testing.T, data string) func(method, path, body string) (int, string) {
	t.Helper()
	port := freePort(t)
	startServe(t, data, port, strings.NewReader("s3cret\n"), "--launch-secret-stdin")
	waitHealthy(t, port)
	client := &http.Client{Timeout: 30 * time.Second}
	return func(method, path, body string) (int, string) {
		req, err := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, path), strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer s3cret")
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.TrimSpace(string(b))
	}
}

// Import and export over HTTP answer like `identity import --ncryptsec-stdin`
// and `identity export --format ncryptsec` with --json, against the real binary.
func TestServeBackupEndpointsMatchCLI(t *testing.T) {
	data, other, fresh := dataDir(t), dataDir(t), dataDir(t)
	// Plaintext keystores need no keychain, so serve unlocks them.
	require.Equal(t, 0, cliStdin(t, data, "", "identity", "create", "--nickname", "alice").code)
	require.Equal(t, 0, cliStdin(t, other, "", "identity", "create", "--nickname", "carol").code)
	exported := cliStdin(t, other, "bpw\n", "identity", "export", "--nickname", "carol", "--format", "ncryptsec")
	require.Equal(t, 0, exported.code, exported.stderr)
	var carol struct{ Data map[string]string }
	require.NoError(t, json.Unmarshal([]byte(exported.stdout), &carol))
	api := serveAPI(t, data)

	// Import: same data as the CLI importing the same backup elsewhere.
	importBody := func(nick, pass string) string {
		return fmt.Sprintf(`{"nickname":%q,"ncryptsec":%q,"backup_password":%q}`, nick, carol.Data["ncryptsec"], pass)
	}
	code, got := api("POST", "/v1/identities/import", importBody("bob", "bpw"))
	require.Equal(t, 200, code, got)
	want := cliStdin(t, fresh, "bpw\n"+carol.Data["ncryptsec"]+"\n", "identity", "import", "--nickname", "bob", "--ncryptsec-stdin")
	require.Equal(t, 0, want.code, want.stderr)
	assert.JSONEq(t, want.stdout, got)

	// Errors: same envelope as the CLI's on the same keystore.
	for _, c := range []struct {
		status     int
		nick, pass string
		ncryptsec  string
	}{
		{403, "dave", "wrong", carol.Data["ncryptsec"]}, // HTTP 403; same envelope as the CLI
		{400, "dave", "bpw", "ncryptsec1qqqq"},
		{409, "alice", "bpw", carol.Data["ncryptsec"]},
		{409, "dave", "bpw", carol.Data["ncryptsec"]}, // npub_exists: bob holds it
	} {
		body := fmt.Sprintf(`{"nickname":%q,"ncryptsec":%q,"backup_password":%q}`, c.nick, c.ncryptsec, c.pass)
		code, got := api("POST", "/v1/identities/import", body)
		cli := cliStdin(t, data, c.pass+"\n"+c.ncryptsec+"\n", "identity", "import", "--nickname", c.nick, "--ncryptsec-stdin")
		assert.Equal(t, c.status, code, got)
		assert.JSONEq(t, strings.TrimSpace(cli.stderr), got)
	}

	// Export: same fields as the CLI; the backup restores the same key.
	code, got = api("POST", "/v1/identities/alice/export", `{"backup_password":"bpw2"}`)
	require.Equal(t, 200, code, got)
	cli := cliStdin(t, data, "bpw2\n", "identity", "export", "--nickname", "alice", "--format", "ncryptsec")
	require.Equal(t, 0, cli.code, cli.stderr)
	var httpOut, cliOut struct {
		OK   bool
		Data map[string]string
	}
	require.NoError(t, json.Unmarshal([]byte(got), &httpOut))
	require.NoError(t, json.Unmarshal([]byte(cli.stdout), &cliOut))
	assert.Equal(t, cliOut.Data["npub"], httpOut.Data["npub"])
	assert.Equal(t, cliOut.Data["nickname"], httpOut.Data["nickname"])
	assert.Len(t, httpOut.Data, len(cliOut.Data))
	restored := cliStdin(t, dataDir(t), "bpw2\n"+httpOut.Data["ncryptsec"]+"\n", "identity", "import", "--nickname", "x", "--ncryptsec-stdin")
	require.Equal(t, 0, restored.code, restored.stderr)
	assert.Contains(t, restored.stdout, httpOut.Data["npub"])

	code, got = api("POST", "/v1/identities/zed/export", `{"backup_password":"bpw2"}`)
	cli = cliStdin(t, data, "bpw2\n", "identity", "export", "--nickname", "zed", "--format", "ncryptsec")
	assert.Equal(t, 404, code) // the CLI's other_error is identity_not_found over HTTP
	assert.JSONEq(t, httpRemap(t, strings.TrimSpace(cli.stderr), "other_error", "identity_not_found"), got)
}
