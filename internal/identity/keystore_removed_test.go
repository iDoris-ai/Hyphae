package identity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fiatjaf.com/nostr"
	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/common"
)

// A write to a keystore that was removed after it was loaded fails instead of
// writing a new plaintext keystore with only that change.
func TestTransactionRefusesRemovedKeystore(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	ks, err := LoadKeyStore()
	require.NoError(t, err)
	_, err = CreateIdentityWithPassword(ks, "alice", "pw")
	require.NoError(t, err)
	dir, err := EnsureKeyStore()
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(dir, KeyStoreFile)))

	err = AddContact(ks, "bob", common.EncodeNpub(nostr.Generate().Public()))
	var exitErr *common.ExitError
	require.True(t, errors.As(err, &exitErr) && exitErr.Code == common.ErrCodeWriteConflict, "err = %v", err)
	_, statErr := os.Stat(filepath.Join(dir, KeyStoreFile))
	require.True(t, os.IsNotExist(statErr), "keystore recreated: %v", statErr)
}
