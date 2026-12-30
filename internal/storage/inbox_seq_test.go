package storage

import (
	"fmt"
	"testing"

	"github.com/iDoris-ai/hyphae/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seqMsg(id, to string, createdAt int64) *types.StoredMessage {
	return &types.StoredMessage{ID: id, SenderNpub: "npub1sender", RecipientNpub: to, Content: "c-" + id, Plaintext: "p-" + id, CreatedAt: createdAt}
}

func seqIDs(msgs []SeqMessage) []string {
	ids := make([]string, len(msgs))
	for i, m := range msgs {
		ids[i] = m.ID
	}
	return ids
}

// The sequence follows arrival, not created_at; after returns only newer
// rows in order; an upsert keeps a row's seq; seq survives reopening.
func TestGetInboxAfter(t *testing.T) {
	store, cleanup := setupTestDB(t)
	defer cleanup()
	// created_at deliberately runs backwards against arrival.
	for i := 0; i < 5; i++ {
		require.NoError(t, store.StoreMessage(seqMsg(fmt.Sprintf("m%d", i), "npub1me", int64(100-i))))
	}
	require.NoError(t, store.StoreMessage(seqMsg("other", "npub1other", 1)))

	all, err := store.GetInboxAfter("npub1me", 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"m0", "m1", "m2", "m3", "m4"}, seqIDs(all))
	for i := 1; i < len(all); i++ {
		assert.Greater(t, all[i].Seq, all[i-1].Seq)
	}
	assert.Equal(t, "p-m0", all[0].Plaintext)

	page, err := store.GetInboxAfter("npub1me", all[1].Seq, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"m2", "m3"}, seqIDs(page))

	// A redelivered message keeps its place.
	require.NoError(t, store.StoreMessage(&types.StoredMessage{ID: "m1", SenderNpub: "npub1sender", RecipientNpub: "npub1me", CreatedAt: 99, IsIncoming: true}))
	again, err := store.GetInboxAfter("npub1me", 0, 10)
	require.NoError(t, err)
	assert.Equal(t, all[1].Seq, again[1].Seq)
	assert.True(t, again[1].IsIncoming)

	require.NoError(t, store.StoreMessage(seqMsg("m5", "npub1me", 1)))
	newer, err := store.GetInboxAfter("npub1me", all[4].Seq, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"m5"}, seqIDs(newer))

	none, err := store.GetInboxAfter("npub1me", newer[0].Seq, 10)
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)

	cleanup()
	db, err := InitDB()
	require.NoError(t, err)
	defer db.Close()
	reopened, err := NewMessageStore(db).GetInboxAfter("npub1me", 0, 10)
	require.NoError(t, err)
	assert.Equal(t, seqIDs(again)[:5], seqIDs(reopened)[:5])
	for i := range 5 {
		assert.Equal(t, again[i].Seq, reopened[i].Seq)
	}
}

// GetInboxPage: desc returns the newest rows first; before bounds the window.
func TestGetInboxPage(t *testing.T) {
	store, cleanup := setupTestDB(t)
	defer cleanup()
	for i := 0; i < 4; i++ {
		require.NoError(t, store.StoreMessage(seqMsg(fmt.Sprintf("m%d", i), "npub1me", int64(i))))
	}
	require.NoError(t, store.StoreMessage(seqMsg("other", "npub1other", 1)))
	all, err := store.GetInboxPage("npub1me", 0, 0, false, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"m0", "m1", "m2", "m3"}, seqIDs(all))

	desc, err := store.GetInboxPage("npub1me", 0, 0, true, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"m3", "m2"}, seqIDs(desc))
	older, err := store.GetInboxPage("npub1me", 0, desc[1].Seq, true, 2)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m0"}, seqIDs(older))
	window, err := store.GetInboxPage("npub1me", all[0].Seq, all[3].Seq, false, 10)
	require.NoError(t, err)
	assert.Equal(t, []string{"m1", "m2"}, seqIDs(window))
	none, err := store.GetInboxPage("npub1me", 0, all[0].Seq, true, 10)
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)
}
