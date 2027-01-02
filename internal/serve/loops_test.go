package serve

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fiatjaf.com/nostr"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/daemon"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// The vault tells the loops the default identity on unlock, a new one after
// a sync, and "" when the keystore locks.
func TestVaultReportsDefaultIdentity(t *testing.T) {
	useDataDir(t)
	seedKeystore(t, "pw")
	kc := newFakeKeychain()
	kc.items["acct"] = "pw"
	v := newVault(kc, "acct")
	var got []string
	v.onIdentity = func(npub string) { got = append(got, npub) }
	autoUnlock(v)
	alice := v.ks.Identities["alice"].Npub
	if len(got) != 1 || got[0] != alice {
		t.Fatalf("after unlock: %q", got)
	}
	if v.copyUnlocked().Identities["alice"].Npub != alice {
		t.Fatal("copy lacks alice")
	}
	h := newHandler(4321, "s3cret", "dev", v)
	if code, body := call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"bob","default":true}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if last := got[len(got)-1]; last == alice || last == "" {
		t.Fatalf("after default change: %q", got)
	}
	dir, _ := dataroot.Dir()
	if err := os.Remove(filepath.Join(dir, identity.KeyStoreFile)); err != nil {
		t.Fatal(err)
	}
	call(t, h, "POST", "/v1/identities", "application/json", "", `{"nickname":"carol"}`)
	if got[len(got)-1] != "" || v.copyUnlocked() != nil {
		t.Fatalf("after lock: %q", got)
	}
}

// The loops start for an offered identity, take a fresh keystore copy for an
// inbox scan, and stop promptly once their context ends, so serve can stop
// them before it releases the lock.
func TestLoopsStopWhenCanceled(t *testing.T) {
	_, v := unlockedHandler(t)
	messaging.ResetStoreForTest()
	t.Cleanup(messaging.ResetStoreForTest)
	r, _ := relayconfig.New()
	if err := r.Set([]string{"ws://127.0.0.1:1"}); err != nil {
		t.Fatal(err)
	}
	copies := make(chan struct{}, 64)
	ctx, cancel := context.WithCancel(context.Background())
	l := startLoops(ctx, func() *types.KeyStore {
		select {
		case copies <- struct{}{}:
		default:
		}
		return v.copyUnlocked()
	})
	alice := v.ks.Identities["alice"].Npub
	l.offer(alice)
	l.offer(alice) // a repeat neither blocks nor restarts
	// One copy to start the loops, one more for the first inbox scan.
	for range 2 {
		select {
		case <-copies:
		case <-time.After(5 * time.Second):
			t.Fatal("the loops did not start")
		}
	}
	cancel()
	stopped := make(chan struct{})
	go func() { l.wait(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("loops did not stop within 3 s of cancel")
	}
}

// lockedBuffer is a log the loops and the test share.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The host captures serve's stderr, so the loops log that a message arrived
// and from whom, never its text (`hyphae daemon` keeps its preview).
func TestServeLoopsLogNoMessageContent(t *testing.T) {
	_, v := unlockedHandler(t)
	messaging.ResetStoreForTest()
	t.Cleanup(messaging.ResetStoreForTest)
	url := useRelay(t)
	me := v.ks.Identities["alice"]
	alicePK, err := common.ParsePublicKey(me.Npub)
	if err != nil {
		t.Fatal(err)
	}
	const secret = "the secret plan for tuesday"
	event, err := messaging.BuildAgentMessageEvent(nostr.Generate(), alicePK, secret, nostr.Now())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	relay, err := nostr.RelayConnect(ctx, url, nostr.RelayOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := relay.Publish(ctx, *event); err != nil {
		t.Fatal(err)
	}
	relay.Close()

	var log lockedBuffer
	loopCtx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = daemon.RunServeLoops(loopCtx, v.copyUnlocked, me, &log) }()
	for !strings.Contains(log.String(), "New message from") && ctx.Err() == nil {
		time.Sleep(20 * time.Millisecond)
	}
	stop()
	<-done
	out := log.String()
	if !strings.Contains(out, "New message from") || strings.Contains(out, "secret") {
		t.Fatalf("log: %s", out)
	}
	store, _ := messaging.GetStore()
	if got, err := store.GetInbox(me.Npub, 10); err != nil || len(got) != 1 || got[0].Plaintext != secret {
		t.Fatalf("stored: %v %+v", err, got) // stored, just not logged
	}
}

// Unlocked without a default identity, the vault offers "" and every keystore
// copy re-offers it; the loops must wait, not spin reading the store.
func TestLoopsIdleWithoutDefaultIdentity(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	var l *loops
	var calls atomic.Int64
	l = startLoops(ctx, func() *types.KeyStore {
		calls.Add(1)
		l.offer("") // what the vault's sync does on every read
		return &types.KeyStore{Identities: map[string]*types.Identity{}}
	})
	l.offer("")
	time.Sleep(100 * time.Millisecond)
	cancel()
	<-l.done
	if n := calls.Load(); n > 1 {
		t.Fatalf("keystore copied %d times in 100ms with no default identity", n)
	}
}
