package daemon

import (
	"context"
	"io"
	"time"

	"github.com/iDoris-ai/hyphae/internal/relayconfig"
	"github.com/iDoris-ai/hyphae/internal/relayquery"
	"github.com/iDoris-ai/hyphae/pkg/types"
)

// noContentKey marks a context whose inbox scan logs no message text.
type noContentKey struct{}

// RunServeLoops runs, until ctx is done, the part of `hyphae daemon` that
// `hyphae serve` needs: the outbox retry loop (every 60 s), the inbox scan
// that stores incoming messages for me (every 30 s) and the hourly outbox
// cleanup. Each inbox scan takes a fresh copy of the unlocked keystore from
// keystore (nil skips the scan), so contacts added meanwhile count; relays
// are read from the relay configuration on every pass. The host captures
// serve's stderr, so the log names senders but never shows message text.
// Desktop notifications, auto-reply, card refresh and control sync stay
// with `hyphae daemon`.
func RunServeLoops(ctx context.Context, keystore func() *types.KeyStore, me *types.Identity, log io.Writer) error {
	logger := newDaemonLogger(log)
	ctx = context.WithValue(withDaemonLogger(ctx, logger), noContentKey{}, true)
	relays := func() []string {
		r, err := relayconfig.New()
		if err == nil {
			var res relayconfig.Resolution
			if res, err = r.Resolve(nil); err == nil {
				return res.Relays
			}
		}
		logger.printf("[%s] ⚠️  relay configuration: %v\n", time.Now().Format("15:04:05"), err)
		return nil
	}
	seen := newSeenSet()
	preloadRecentSeenWithLogger(seen, me.Npub, logger)
	work := daemonRuntimeWork{
		processOutbox: func() error {
			processOutbox(ctx, me, relays())
			return nil
		},
		scanInbox: func() error {
			ks := keystore()
			if ks == nil {
				return nil
			}
			_, _, err := watchInboxObserved(ctx, me, ks, seen, relays(), false, false, relayquery.Walk, logger, relayScanObserver{})
			return err
		},
		cleanup: func() { cleanupOutboxWithLogger(logger) },
	}
	return runDaemonRuntime(ctx, logger, nil, 60*time.Second, 30*time.Second, time.Hour, work)
}
