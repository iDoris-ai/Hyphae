//go:build darwin || linux

package intentcli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"fiatjaf.com/nostr"
	"fiatjaf.com/nostr/nip19"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/identity"
)

// A FIFO at the lock path opens (O_NONBLOCK) but is not a regular file.
func TestLockFileMustBeRegular(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	alice := nostr.Generate()
	dir := filepath.Join(home, identity.KeyStoreDirName, "intent", nip19.EncodeNpub(alice.Public()))
	require.NoError(t, os.MkdirAll(dir, 0700))
	require.NoError(t, syscall.Mkfifo(filepath.Join(dir, "lock"), 0600))
	_, err := ListRecords(alice)
	require.ErrorContains(t, err, "lock path is not a regular file")
}
