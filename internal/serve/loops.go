package serve

import (
	"context"
	"os"

	"github.com/iDoris-ai/hyphae/internal/daemon"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// loops runs the daemon's inbox and outbox loops for the default identity of
// the unlocked keystore, as `hyphae daemon` does. The vault offers the
// default identity's npub whenever it changes ("" when locked); the loops
// restart for a new identity and stop when there is none.
type loops struct {
	copyKS func() *types.KeyStore // a private copy of the unlocked keystore, nil when locked
	want   chan string
	done   chan struct{}
}

func startLoops(ctx context.Context, copyKS func() *types.KeyStore) *loops {
	l := &loops{copyKS: copyKS, want: make(chan string, 1), done: make(chan struct{})}
	go l.run(ctx)
	return l
}

// offer never blocks; only the latest npub counts. Callers are serialized by
// the vault's mu.
func (l *loops) offer(npub string) {
	select {
	case <-l.want:
	default:
	}
	l.want <- npub
}

func (l *loops) run(ctx context.Context) {
	defer close(l.done)
	type current struct {
		npub   string
		cancel context.CancelFunc
		done   chan struct{}
	}
	var cur *current
	stop := func() {
		if cur != nil {
			cur.cancel()
			<-cur.done
			cur = nil
		}
	}
	defer stop()
	for {
		var npub string
		select {
		case <-ctx.Done():
			return
		case npub = <-l.want:
		}
		if cur != nil && npub == cur.npub {
			continue
		}
		stop()
		if npub == "" { // no default identity: wait for one, don't read the store
			continue
		}
		ks := l.copyKS()
		if ks == nil {
			continue
		}
		me, ok := ks.Identities[ks.DefaultIdentity]
		if !ok || me.Npub != npub {
			continue // changed again since the offer; a newer offer follows
		}
		loopCtx, cancel := context.WithCancel(ctx)
		cur = &current{npub: npub, cancel: cancel, done: make(chan struct{})}
		go func(done chan struct{}) {
			defer close(done)
			_ = daemon.RunServeLoops(loopCtx, l.copyKS, me, os.Stderr)
		}(cur.done)
	}
}

// wait waits for the loops to stop after ctx is done. It has no timeout:
// they must not write after the lock is released, and their relay calls
// end with ctx.
func (l *loops) wait() { <-l.done }
