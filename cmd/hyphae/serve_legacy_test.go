package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An old data directory made by the CLI merges into the one serve runs on,
// and the CLI then sees the same identities and contacts with the same keys.
func TestServeImportLegacy(t *testing.T) {
	old := filepath.Join(t.TempDir(), ".hyphae")
	require.NoError(t, os.MkdirAll(old, 0o700))
	for _, n := range []string{"bob", "dave"} {
		got := cliStdin(t, old, "oldpw\n", "identity", "create", "--nickname", n, "--password-stdin")
		require.Equal(t, 0, got.code, got.stderr)
	}
	require.Equal(t, 0, cliStdin(t, old, "", "contact", "add", "--nickname", "carol", "--npub", common.EncodeNpub(nostr.Generate().Public())).code)
	data := dataDir(t)
	require.Equal(t, 0, cliStdin(t, data, "", "identity", "create", "--nickname", "alice").code)
	api := serveAPI(t, data)

	code, got := api("POST", "/v1/identities/import-legacy", fmt.Sprintf(`{"from":%q,"password":"oldpw"}`, old))
	require.Equal(t, 200, code, got)
	assert.JSONEq(t, `{"ok":true,"data":{"identities":["bob","dave"],"skipped_identities":[],"contacts":["carol"],"skipped_contacts":[]}}`, got)

	list := cliStdin(t, data, "", "identity", "list")
	assert.Contains(t, list.stdout, `"nickname":"bob"`)
	assert.Contains(t, cliStdin(t, data, "", "contact", "list").stdout, `"nickname":"carol"`)
	// bob's key is the old one: both directories export the same npub.
	for _, dir := range []struct{ path, stdin string }{{old, "oldpw\nb\n"}, {data, "b\n"}} {
		args := []string{"identity", "export", "--nickname", "bob", "--format", "ncryptsec"}
		if dir.path == old {
			args = append(args, "--password-stdin")
		}
		out := cliStdin(t, dir.path, dir.stdin, args...)
		require.Equal(t, 0, out.code, out.stderr)
		var env struct{ Data map[string]string }
		require.NoError(t, json.Unmarshal([]byte(out.stdout), &env))
		assert.Contains(t, list.stdout, env.Data["npub"])
	}
}
