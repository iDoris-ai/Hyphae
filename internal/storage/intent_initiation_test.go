package storage

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/iDoris-ai/hyphae/internal/social/contact"
)

// Ten new stranger sessions per 24 hours; the eleventh is refused until the
// oldest leaves the window.
func TestReserveInitiationDailyCap(t *testing.T) {
	s := newRelationStore(t)
	for i := 0; i < contact.DailyLimit; i++ {
		require.NoError(t, s.ReserveInitiation("me", fmt.Sprintf("p%d", i), fmt.Sprintf("s%d", i), false, relNow+int64(i)))
	}
	err := s.ReserveInitiation("me", "late", "s-late", false, relNow+100)
	var dl *contact.DailyLimitError
	require.True(t, errors.As(err, &dl), err)
	require.Equal(t, relNow+contact.Window, dl.ResetsAt)
	q, err := s.Quota("me", relNow+100)
	require.NoError(t, err)
	require.Equal(t, contact.DailyLimit, q.Used, "the refusal records nothing")

	require.NoError(t, s.ReserveInitiation("me", "late", "s-late", false, relNow+contact.Window))
	err = s.ReserveInitiation("me", "later", "s-later", false, relNow+contact.Window)
	require.True(t, errors.As(err, &dl), "only one slot freed")
}

// Intent sessions and first direct messages share one quota.
func TestReserveInitiationSharesQuotaWithMessages(t *testing.T) {
	s := newRelationStore(t)
	for i := 0; i < contact.DailyLimit; i++ {
		_, err := s.ReserveSend("me", fmt.Sprintf("p%d", i), false, relNow)
		require.NoError(t, err)
	}
	var dl *contact.DailyLimitError
	require.True(t, errors.As(s.ReserveInitiation("me", "x", "s", false, relNow), &dl))
}

func TestReserveInitiationExemptsFriendsAndContacts(t *testing.T) {
	s := newRelationStore(t)
	_, err := s.Update("me", "friend", relNow, func(p PeerRelation) (PeerRelation, error) {
		p.Relation.State = contact.Friend
		return p, nil
	})
	require.NoError(t, err)
	for i := 0; i < contact.DailyLimit+2; i++ {
		require.NoError(t, s.ReserveInitiation("me", "friend", fmt.Sprintf("f%d", i), false, relNow))
		require.NoError(t, s.ReserveInitiation("me", "contact", fmt.Sprintf("c%d", i), true, relNow))
	}
	q, err := s.Quota("me", relNow)
	require.NoError(t, err)
	require.Zero(t, q.Used)

	_, err = s.Update("me", "contact", relNow, func(p PeerRelation) (PeerRelation, error) {
		p.Relation.State = contact.Blocked
		return p, nil
	})
	require.NoError(t, err)
	require.ErrorIs(t, s.ReserveInitiation("me", "contact", "c-new", true, relNow), contact.ErrPeerBlocked,
		"a stored block beats the contact list")
}

func TestReserveInitiationIsIdempotent(t *testing.T) {
	s := newRelationStore(t)
	for i := 0; i < 3; i++ {
		require.NoError(t, s.ReserveInitiation("me", "eve", "s1", false, relNow+int64(i)))
	}
	q, err := s.Quota("me", relNow+5)
	require.NoError(t, err)
	require.Equal(t, 1, q.Used)
	require.NoError(t, s.ReserveInitiation("me", "eve", "s2", false, relNow+6))
	q, err = s.Quota("me", relNow+6)
	require.NoError(t, err)
	require.Equal(t, 2, q.Used, "a second session with the same peer is a new session")
	require.NoError(t, s.ReserveInitiation("other", "eve", "s1", false, relNow+6))
	q, err = s.Quota("other", relNow+6)
	require.NoError(t, err)
	require.Equal(t, 1, q.Used, "sessions are per identity")
}

func TestReserveInitiationIsAtomic(t *testing.T) {
	s := newRelationStore(t)
	const workers = 3 * contact.DailyLimit // 15 sessions, two calls each
	var (
		wg sync.WaitGroup
		mu sync.Mutex
		ok int
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Two workers per session: distinct sessions race for slots, and
			// duplicates race on the same session.
			if err := s.ReserveInitiation("me", fmt.Sprintf("p%d", i/2), fmt.Sprintf("s%d", i/2), false, relNow); err == nil {
				mu.Lock()
				ok++
				mu.Unlock()
			}
		}(i)
	}
	wg.Wait()
	require.Equal(t, 2*contact.DailyLimit, ok, "ten sessions fit, each with its duplicate")
	q, err := s.Quota("me", relNow)
	require.NoError(t, err)
	require.Equal(t, contact.DailyLimit, q.Used, "one initiation per session, not one per racing call")
	require.Error(t, s.ReserveInitiation("me", "x", "s-extra", false, relNow))
}
