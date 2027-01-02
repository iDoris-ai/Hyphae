package daemon

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/audit"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/groupchat"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/notify"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
	"github.com/iDoris-ai/hyphae/internal/relayquery"
	"github.com/iDoris-ai/hyphae/internal/social/contact"
	"github.com/iDoris-ai/hyphae/internal/storage"
	"github.com/iDoris-ai/hyphae/pkg/crypto"
	"github.com/iDoris-ai/hyphae/pkg/types"
	"github.com/urfave/cli/v3"
)

const (
	maxSeenMessages         = 10000
	relayDialTimeout        = 5 * time.Second
	daemonGroupProviderName = "group"
)

// daemonGroupRetryDecision is the live handoff label.
// ReconcileAccepted names a cleanup-pending group route, so this handoff uses another value.
const daemonGroupRetryDecision groupchat.ReconcileDecision = "retry"

// daemonGroupProviders is the registry processOutbox consults for group rows.
// Tests replace the pointer. Production gets groupPublisher on the first outbox pass.
var daemonGroupProviders = groupchat.NewGroupProviderRegistry()

// seenSet is a bounded set of recently-seen event IDs with FIFO eviction.
// When the underlying map exceeds maxSeenMessages, the oldest 10% are evicted.
// This bounds memory while keeping recent dedup cheap.
type seenSet struct {
	seen  map[string]bool
	order []string
}

func newSeenSet() *seenSet {
	return &seenSet{
		seen:  make(map[string]bool, maxSeenMessages),
		order: make([]string, 0, maxSeenMessages),
	}
}

func (s *seenSet) Has(id string) bool {
	return s.seen[id]
}

func (s *seenSet) Add(id string) {
	if s.seen[id] {
		return
	}
	s.seen[id] = true
	s.order = append(s.order, id)
	if len(s.order) > maxSeenMessages {
		evictN := maxSeenMessages / 10
		for i := 0; i < evictN; i++ {
			delete(s.seen, s.order[i])
		}
		s.order = s.order[evictN:]
	}
}

// DaemonCmd runs the background daemon
var DaemonCmd = &cli.Command{
	Name:  "daemon",
	Usage: "Run background daemon",
	Description: `Background daemon that:
1. Retries failed outgoing messages from outbox
2. Watches for new incoming messages
3. Cleans up old entries

Run this in a separate terminal or as a system service.`,
	Flags: []cli.Flag{
		&cli.StringFlag{
			Name:    "identity",
			Aliases: []string{"i"},
			Usage:   "Identity to run daemon for (default: use default identity)",
		},
		&cli.StringSliceFlag{
			Name:    "relay",
			Aliases: []string{"r"},
			Usage:   "Relay URL(s) to watch and publish auto-replies through (repeatable). Default: " + relayconfig.DefaultRelay,
		},
		&cli.IntFlag{
			Name:    "retry-interval",
			Aliases: []string{"R"},
			Usage:   "Outbox retry interval (seconds)",
			Value:   60,
		},
		&cli.IntFlag{
			Name:    "watch-interval",
			Aliases: []string{"w"},
			Usage:   "Inbox watch interval (seconds)",
			Value:   30,
		},
		&cli.BoolFlag{
			Name:    "notify",
			Aliases: []string{"n"},
			Usage:   "Send desktop notifications for new messages",
			Value:   true,
		},
		&cli.BoolFlag{
			Name:    "auto-reply",
			Aliases: []string{"a"},
			Usage:   "Automatically reply to incoming messages",
			Value:   false,
		},
		&cli.BoolFlag{
			Name:  "password-stdin",
			Usage: "Read an encrypted keystore password from stdin",
		},
	},
	Action: func(ctx context.Context, c *cli.Command) error {
		retryInterval, watchInterval, err := validateDaemonIntervals(int64(c.Int("retry-interval")), int64(c.Int("watch-interval")))
		if err != nil {
			return common.NewExitError(common.ErrCodeUser, err)
		}

		homeLock, err := acquireDaemonHomeLock()
		if err != nil {
			if errors.Is(err, errDaemonHomeLocked) {
				return common.NewExitError(common.ErrCodeWriteConflict, err)
			}
			return fmt.Errorf("acquire daemon home lock: %w", err)
		}
		defer homeLock.Close()

		jsonMode := common.JSONMode(c)
		ks, err := identity.LoadKeyStoreForCommand(identity.KeyStoreCommandOptions{
			JSONMode: jsonMode, RequireSecret: true, PasswordStdin: c.Bool("password-stdin"), Stdin: os.Stdin,
		})
		if err != nil {
			return err
		}

		myIdentity, err := identity.GetIdentity(ks, c.String("identity"))
		if err != nil {
			return err
		}

		relays, err := common.ResolveRelays(c)
		if err != nil {
			return err
		}
		if len(relays) == 0 {
			relays = []string{relayconfig.DefaultRelay}
		}
		useNotify := c.Bool("notify")
		autoReply := c.Bool("auto-reply")

		logWriter := io.Writer(os.Stdout)
		if jsonMode {
			logWriter = os.Stderr
		}
		logger := newDaemonLogger(logWriter)
		var status *StatusStream
		if jsonMode {
			generation, err := newDaemonStatusGeneration()
			if err != nil {
				return err
			}
			status, err = NewStatusStream(os.Stdout, generation, os.Getpid(), myIdentity.Npub, time.Now(), len(relays))
			if err != nil {
				return err
			}
		}
		daemonCtx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		daemonCtx = withDaemonLogger(daemonCtx, logger)

		if !jsonMode {
			logger.printf("🚀 Starting daemon for '%s'\n", myIdentity.Nickname)
			logger.printf("   Relays: %v\n", relays)
			logger.printf("   Outbox retry interval: %v\n", retryInterval)
			logger.printf("   Inbox watch interval: %v\n", watchInterval)
			logger.printf("   Notifications: %v\n", useNotify)
			logger.printf("   Auto-reply: %v\n", autoReply)
			logger.println("   Press Ctrl+C to stop")
		}

		// The in-memory set avoids repeated work during this process. The
		// atomic SQLite incoming-once write is the durable duplicate guard
		// when events are delivered again after a restart.
		cards := newCardRefresher(myIdentity, ks, relays, useNotify, logger)
		seen := newSeenSet()
		preloadRecentSeenWithLogger(seen, myIdentity.Npub, logger)
		work := daemonRuntimeWork{
			processOutbox: func() error {
				processOutbox(daemonCtx, myIdentity, relays)
				return nil
			},
			scanInbox: func() error {
				if status == nil {
					_, _, err := watchInboxObserved(daemonCtx, myIdentity, ks, seen, relays, useNotify, autoReply, relayquery.Walk, logger, relayScanObserver{})
					return err
				}
				if err := status.BeginScan(time.Now()); err != nil {
					return err
				}
				observer := relayScanObserver{
					begin: func(index int) error { return status.BeginRelay(index, time.Now()) },
					finish: func(result relayScanResult) error {
						return status.FinishRelay(result.RelayIndex, result.Stats, result.NewMessages, result.ProcessingFailures, result.QueryFailed, result.Canceled, time.Now())
					},
				}
				_, _, scanErr := watchInboxObserved(daemonCtx, myIdentity, ks, seen, relays, useNotify, autoReply, relayquery.Walk, logger, observer)
				if errors.Is(scanErr, errStatusOutput) || errors.Is(scanErr, errStatusTransition) {
					return scanErr
				}
				finishErr := status.FinishScan(daemonCtx.Err() != nil, time.Now())
				if errors.Is(finishErr, errStatusOutput) || errors.Is(finishErr, errStatusTransition) {
					return finishErr
				}
				return errors.Join(scanErr, finishErr)
			},
			cleanup: func() {
				cleanupOutboxWithLogger(logger)
				cards.run(daemonCtx)
			},
		}
		go cards.run(daemonCtx) // publishing must not delay the first inbox scan
		go runControlSync(daemonCtx, myIdentity, ks, relays, watchInterval, logger)
		return runDaemonRuntime(daemonCtx, logger, status, retryInterval, watchInterval, time.Hour, work)
	},
}

func validateDaemonIntervals(retrySeconds, watchSeconds int64) (time.Duration, time.Duration, error) {
	convert := func(name string, seconds int64) (time.Duration, error) {
		if seconds <= 0 || seconds > math.MaxInt64/int64(time.Second) {
			return 0, fmt.Errorf("%s must be a positive number of seconds within range", name)
		}
		return time.Duration(seconds) * time.Second, nil
	}
	retry, err := convert("retry-interval", retrySeconds)
	if err != nil {
		return 0, 0, err
	}
	watch, err := convert("watch-interval", watchSeconds)
	if err != nil {
		return 0, 0, err
	}
	return retry, watch, nil
}

// processOutbox retries failed messages. Each relay attempt gets its own
// timeout so a slow relay does not starve the rest.
//
// Outbox transitions are saved as they occur. A crash after a relay ACK but
// before the matching entry is removed can still cause a later retry; this
// loop does not claim exactly-once delivery.
func processOutbox(ctx context.Context, myIdentity *types.Identity, relays []string) {
	processOutboxWithLogger(ctx, myIdentity, relays, daemonLoggerForContext(ctx))
}

func processOutboxWithLogger(ctx context.Context, myIdentity *types.Identity, relays []string, logger *daemonLogger) {
	if ctx.Err() != nil {
		return
	}
	outbox, err := messaging.LoadOutbox()
	if err != nil {
		logger.printf("[%s] ⚠️  Failed to load outbox: %v\n", time.Now().Format("15:04:05"), err)
		return
	}

	ensureGroupPublisher(ctx, relays)
	retryDaemonGroupOutbox(ctx, logger, outbox, time.Now().Unix())

	pending := messaging.GetPendingOutbox(outbox)
	if len(pending) == 0 {
		return
	}

	logger.printf("[%s] 📤 Processing %d pending messages...\n",
		time.Now().Format("15:04:05"), len(pending))

	successCount := 0
	failCount := 0

	for _, entry := range pending {
		if ctx.Err() != nil {
			return
		}
		// Check if it's time to retry (exponential backoff)
		if entry.LastAttempt > 0 {
			backoff := time.Duration(entry.RetryCount*entry.RetryCount) * time.Second
			if backoff > 5*time.Minute {
				backoff = 5 * time.Minute
			}
			if time.Now().Unix()-entry.LastAttempt < int64(backoff.Seconds()) {
				continue // Skip, not time yet
			}
		}

		result, err := messaging.AttemptSend(ctx, outbox, entry, relays, relayDialTimeout)
		if !result.Attempted {
			// Never got as far as dialing a relay (e.g. unparseable
			// EventJSON) -- skip without counting as a send failure, same
			// as the original inline "continue" on a parse error.
			logger.printf("   ⚠️  %s...: %v\n", safePrefix(entry.ID, 16), err)
			continue
		}
		if err != nil {
			// A bookkeeping error (status update/remove/history-store)
			// alongside an already-known Sent/MarkedFailed outcome --
			// surfaced, but doesn't change how this attempt is counted.
			logger.printf("   ⚠️  %s...: %v\n", safePrefix(entry.ID, 16), err)
		}

		if result.Sent {
			successCount++
			logger.printf("   ✅ Sent: %s...\n", safePrefix(entry.ID, 16))
		} else {
			if result.MarkedFailed {
				logger.printf("   ❌ Failed (max retries): %s...\n", safePrefix(entry.ID, 16))
			}
			failCount++
		}
	}

	if successCount > 0 || failCount > 0 {
		logger.printf("   Result: %d sent, %d failed\n", successCount, failCount)
	}
}

// retryDaemonGroupOutbox hands each group row to the registered provider.
// Lookup runs before the outbox lock. A missing name logs one line and returns.
// The snapshot compare, the held check, and the expiry check run under the lock.
// Send runs after that lock returns.
// A missing provider, a held row, and an expired token leave the file as it was.
func retryDaemonGroupOutbox(ctx context.Context, logger *daemonLogger, outbox *types.Outbox, now int64) {
	if ctx.Err() != nil || outbox == nil {
		return
	}
	rows := make([]types.OutboxEntry, 0)
	for _, entry := range outbox.Entries {
		if entry.Route == messaging.OutboxRouteGroup {
			rows = append(rows, entry)
		}
	}
	if len(rows) == 0 {
		return
	}
	if _, err := daemonGroupProviders.Lookup(daemonGroupProviderName); err != nil {
		if errors.Is(err, groupchat.ErrGroupProviderNotRegistered) {
			logger.printf("   group provider %s: not_registered\n", daemonGroupProviderName)
			return
		}
		logger.printf("   group provider %s: error: %v\n", daemonGroupProviderName, err)
		return
	}
	for _, entry := range rows {
		if ctx.Err() != nil {
			return
		}
		logger.printf("   group provider %s: %s\n", daemonGroupProviderName, dispatchDaemonGroupEntry(entry, now))
	}
}

func dispatchDaemonGroupEntry(entry types.OutboxEntry, now int64) string {
	token, decision, outcome, send, err := planDaemonGroupRetry(entry, now)
	if err != nil {
		return "error: " + err.Error()
	}
	if !send {
		return outcome
	}
	ran, err := daemonGroupProviders.Dispatch(daemonGroupProviderName, token, now, decision)
	if err != nil {
		if errors.Is(err, groupchat.ErrGroupProviderNotRegistered) {
			return "not_registered"
		}
		return "error: " + err.Error()
	}
	if ran {
		return "called"
	}
	if decision == groupchat.ReconcileHold {
		return "held"
	}
	return "expired"
}

func planDaemonGroupRetry(entry types.OutboxEntry, now int64) (groupchat.GroupSendToken, groupchat.ReconcileDecision, string, bool, error) {
	var (
		token    groupchat.GroupSendToken
		decision groupchat.ReconcileDecision
		outcome  = "error"
		send     bool
	)
	err := messaging.WithGroupOutboxLock(func(path string) error {
		current, ok, err := readDaemonGroupEntry(path, entry.ID)
		if err != nil {
			return err
		}
		if !ok || !groupRetryUnchanged(current, entry) {
			outcome = "changed"
			return nil
		}
		token = groupRetryToken(current, now)
		if groupRetryHeld(current) {
			outcome = "held"
			return nil
		}
		if now < 0 || now >= token.ExpiresAt {
			outcome = "expired"
			return nil
		}
		decision = daemonGroupRetryDecision
		send = true
		return nil
	})
	return token, decision, outcome, send, err
}

func groupRetryUnchanged(current, snapshot types.OutboxEntry) bool {
	return current.Status == snapshot.Status &&
		current.CreatedAt == snapshot.CreatedAt &&
		current.RetryCount == snapshot.RetryCount &&
		current.MaxRetries == snapshot.MaxRetries
}

// SetGroupProviders replaces the registry shared by the daemon and the TUI.
// A nil argument leaves the current registry in place. The previous registry is returned.
func SetGroupProviders(next *groupchat.GroupProviderRegistry) *groupchat.GroupProviderRegistry {
	previous := daemonGroupProviders
	if next != nil {
		daemonGroupProviders = next
	}
	return previous
}

// GroupRetryOutcome hands one group row to the registry processOutbox uses.
// Lookup runs before the outbox lock. The result word matches the daemon log.
func GroupRetryOutcome(entry types.OutboxEntry, now int64) string {
	if entry.Route != messaging.OutboxRouteGroup {
		return "skipped"
	}
	if _, err := daemonGroupProviders.Lookup(daemonGroupProviderName); err != nil {
		if errors.Is(err, groupchat.ErrGroupProviderNotRegistered) {
			return "not_registered"
		}
		return "error: " + err.Error()
	}
	return dispatchDaemonGroupEntry(entry, now)
}

func groupRetryHeld(entry types.OutboxEntry) bool {
	if entry.Status != messaging.OutboxStatusGroupPending {
		return true
	}
	return entry.MaxRetries > 0 && entry.RetryCount >= entry.MaxRetries
}

func groupRetryToken(entry types.OutboxEntry, now int64) groupchat.GroupSendToken {
	expires := now + 1
	if entry.CreatedAt > now || entry.CreatedAt < 0 {
		expires = entry.CreatedAt
	}
	return groupchat.GroupSendToken{ID: entry.ID, ExpiresAt: expires}
}

func readDaemonGroupEntry(path, id string) (types.OutboxEntry, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return types.OutboxEntry{}, false, nil
		}
		return types.OutboxEntry{}, false, err
	}
	var decoded types.Outbox
	if err := json.Unmarshal(data, &decoded); err != nil {
		return types.OutboxEntry{}, false, err
	}
	var found types.OutboxEntry
	seen := 0
	for _, entry := range decoded.Entries {
		if entry.ID == id && entry.Route == messaging.OutboxRouteGroup {
			found = entry
			seen++
		}
	}
	if seen != 1 {
		return types.OutboxEntry{}, false, nil
	}
	return found, true, nil
}

// watchInbox monitors for new messages.
func watchInbox(
	ctx context.Context,
	myIdentity *types.Identity,
	ks *types.KeyStore,
	seen *seenSet,
	relays []string,
	useNotify bool,
	autoReply bool,
) (int, error) {
	count, _, err := watchInboxWithResults(ctx, myIdentity, ks, seen, relays, useNotify, autoReply, relayquery.Walk)
	return count, err
}

// watchInboxWithResults retains one result per configured relay, including
// unvisited relays when cancellation stops the scan early. A consumer can use
// RelayIndex and Visited to keep those relays unknown rather than imply success.
func watchInboxWithResults(
	ctx context.Context,
	myIdentity *types.Identity,
	ks *types.KeyStore,
	seen *seenSet,
	relays []string,
	useNotify bool,
	autoReply bool,
	walk relayWalkFunc,
) (int, []relayScanResult, error) {
	return watchInboxObserved(ctx, myIdentity, ks, seen, relays, useNotify, autoReply, walk, daemonLoggerForContext(ctx), relayScanObserver{})
}

type relayScanObserver struct {
	begin  func(int) error
	finish func(relayScanResult) error
}

func watchInboxObserved(
	ctx context.Context,
	myIdentity *types.Identity,
	ks *types.KeyStore,
	seen *seenSet,
	relays []string,
	useNotify bool,
	autoReply bool,
	walk relayWalkFunc,
	logger *daemonLogger,
	observer relayScanObserver,
) (int, []relayScanResult, error) {
	results := make([]relayScanResult, len(relays))
	for index := range results {
		results[index].RelayIndex = index
	}
	if walk == nil {
		return 0, results, errors.New("relay history walk is required")
	}
	if ctx.Err() != nil {
		return 0, results, ctx.Err()
	}
	recipientPK, err := identity.GetPublicKey(ks, myIdentity.Nickname)
	if err != nil {
		logger.printf("[%s] ⚠️  Failed to get public key: %v\n", time.Now().Format("15:04:05"), err)
		return 0, results, fmt.Errorf("get recipient public key: %w", err)
	}
	recipientSK, err := identity.GetSecretKey(ks, myIdentity.Nickname)
	if err != nil {
		logger.printf("[%s] ⚠️  Failed to get secret key: %v\n", time.Now().Format("15:04:05"), err)
		return 0, results, fmt.Errorf("get recipient secret key: %w", err)
	}

	filter := messaging.BuildAgentMessageFilter(common.PubKeyToHex(recipientPK))

	newCount := 0
	var scanErrors []error

	for index, url := range relays {
		if ctx.Err() != nil {
			return newCount, results, errors.Join(append(scanErrors, ctx.Err())...)
		}
		if observer.begin != nil {
			if err := observer.begin(index); err != nil {
				return newCount, results, err
			}
		}
		var onComplete func(relayScanResult) error
		if observer.finish != nil {
			onComplete = func(result relayScanResult) error {
				result.RelayIndex = index
				result.Visited = true
				return observer.finish(result)
			}
		}
		result, err := watchOneRelayResult(ctx, url, filter, ks, recipientSK, seen, useNotify, autoReply, myIdentity, relays, walk, logger, onComplete)
		result.RelayIndex = index
		result.Visited = true
		results[index] = result
		newCount += result.NewMessages
		if errors.Is(err, errStatusOutput) || errors.Is(err, errStatusTransition) {
			return newCount, results, err
		}
		if err != nil {
			scanErrors = append(scanErrors, fmt.Errorf("relay %s: %w", url, err))
			if ctx.Err() != nil {
				break
			}
		}
	}

	if len(scanErrors) > 0 {
		return newCount, results, errors.Join(scanErrors...)
	}
	if newCount == 0 {
		logger.printf("[%s] Watching... (no new messages)\r", time.Now().Format("15:04:05"))
	}
	return newCount, results, nil
}

// watchOneRelay scans available history from a single relay and returns the
// count of durably stored new events plus any query or processing error.
func watchOneRelay(
	ctx context.Context,
	url string,
	filter nostr.Filter,
	ks *types.KeyStore,
	recipientSK nostr.SecretKey,
	seen *seenSet,
	useNotify bool,
	autoReply bool,
	myIdentity *types.Identity,
	relays []string,
) (int, error) {
	result, err := watchOneRelayResult(ctx, url, filter, ks, recipientSK, seen, useNotify, autoReply, myIdentity, relays, relayquery.Walk, daemonLoggerForContext(ctx), nil)
	return result.NewMessages, err
}

func watchOneRelayResult(
	ctx context.Context,
	url string,
	filter nostr.Filter,
	ks *types.KeyStore,
	recipientSK nostr.SecretKey,
	seen *seenSet,
	useNotify bool,
	autoReply bool,
	myIdentity *types.Identity,
	relays []string,
	walk relayWalkFunc,
	logger *daemonLogger,
	onComplete func(relayScanResult) error,
) (relayScanResult, error) {
	var replies sync.WaitGroup
	type replyRequest struct {
		senderNpub string
		content    string
	}
	var replyMu sync.Mutex
	var deferredReplies []replyRequest
	result, err := watchOneRelayWithHooksResult(ctx, url, filter, ks, recipientSK, seen, useNotify, autoReply, myIdentity, relays, incomingReceiveHooks{
		store: messaging.StoreIncomingMessageOnce,
		classify: func(senderNpub, eventID string) (storage.Receipt, error) {
			return messaging.ClassifyIncoming(ks, myIdentity.Npub, senderNpub, eventID)
		},
		notify: func(title, message string) {
			notify.DesktopNotification(title, message)
			notify.PlaySound()
		},
		reply: func(senderNpub, content string) {
			if onComplete == nil {
				replies.Add(1)
				go func() {
					defer replies.Done()
					sendAutoReply(ctx, myIdentity, ks, senderNpub, content, relays)
				}()
				return
			}
			replyMu.Lock()
			deferredReplies = append(deferredReplies, replyRequest{senderNpub: senderNpub, content: content})
			replyMu.Unlock()
		},
		logf:        logger.printf,
		hideContent: ctx.Value(noContentKey{}) != nil,
	}, walk)
	var completeErr error
	if onComplete != nil {
		completeErr = onComplete(result)
	}
	if errors.Is(completeErr, errStatusOutput) || errors.Is(completeErr, errStatusTransition) {
		return result, completeErr
	}
	replyMu.Lock()
	queuedReplies := append([]replyRequest(nil), deferredReplies...)
	replyMu.Unlock()
	for _, reply := range queuedReplies {
		replies.Add(1)
		go func(reply replyRequest) {
			defer replies.Done()
			sendAutoReply(ctx, myIdentity, ks, reply.senderNpub, reply.content, relays)
		}(reply)
	}
	replies.Wait()
	return result, errors.Join(err, completeErr)
}

type incomingReceiveHooks struct {
	store  func(*nostr.Event, string, string, bool) (bool, error)
	notify func(title, message string)
	reply  func(senderNpub, content string)
	logf   func(string, ...any)
	// hideContent logs that a message arrived, without a preview of it.
	hideContent bool
	// classify applies the stranger rules; nil shows everything (tests).
	classify func(senderNpub, eventID string) (storage.Receipt, error)
}

func watchOneRelayWithHooks(
	ctx context.Context,
	url string,
	filter nostr.Filter,
	ks *types.KeyStore,
	recipientSK nostr.SecretKey,
	seen *seenSet,
	useNotify bool,
	autoReply bool,
	myIdentity *types.Identity,
	relays []string,
	hooks incomingReceiveHooks,
) (int, error) {
	result, err := watchOneRelayWithHooksResult(ctx, url, filter, ks, recipientSK, seen, useNotify, autoReply, myIdentity, relays, hooks, relayquery.Walk)
	return result.NewMessages, err
}

// relayScanResult preserves the query work and incoming-event outcomes from a
// single relay scan. QueryFailed is scoped to the Walk call: a Walk deadline
// with a live parent is a query failure, while Canceled means the caller's
// context was canceled. Neither flag implies that the relay history is complete.
type relayScanResult struct {
	RelayIndex         int
	Visited            bool
	Stats              relayquery.Stats
	NewMessages        int
	ProcessingFailures int
	QueryFailed        bool
	Canceled           bool
}

type relayWalkFunc func(context.Context, string, nostr.Filter, func(nostr.Event) error) (relayquery.Stats, error)

func watchOneRelayWithHooksResult(
	ctx context.Context,
	url string,
	filter nostr.Filter,
	ks *types.KeyStore,
	recipientSK nostr.SecretKey,
	seen *seenSet,
	useNotify bool,
	autoReply bool,
	myIdentity *types.Identity,
	relays []string,
	hooks incomingReceiveHooks,
	walk relayWalkFunc,
) (relayScanResult, error) {
	if walk == nil {
		return relayScanResult{}, errors.New("relay history walk is required")
	}
	newCount := 0
	errorCount := 0
	errorSamples := make([]string, 0, 5)
	filter.Limit = 0 // Walk owns pagination limits and bounds.
	stats, queryErr := walk(ctx, url, filter, func(evt nostr.Event) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		eventID := hex.EncodeToString(evt.ID[:])
		processed, err := processIncomingEvent(&evt, recipientSK, seen, useNotify, autoReply, myIdentity, ks, hooks)
		if err != nil {
			errorCount++
			if len(errorSamples) < cap(errorSamples) {
				errorSamples = append(errorSamples, safePrefix(eventID, 16)+":"+incomingErrorKind(err))
			}
			return nil // A malformed event must not block later valid inbox events.
		}
		if processed {
			newCount++
		}
		return nil
	})

	var receiveErr error
	if errorCount > 0 {
		receiveErr = fmt.Errorf("%d incoming event(s) failed processing (samples: %s)", errorCount, strings.Join(errorSamples, ", "))
	}
	return relayScanResult{
		Stats: stats, NewMessages: newCount, ProcessingFailures: errorCount,
		QueryFailed: queryErr != nil && ctx.Err() == nil,
		Canceled:    ctx.Err() != nil,
	}, errors.Join(queryErr, receiveErr)
}

func incomingErrorKind(err error) string {
	switch {
	case strings.HasPrefix(err.Error(), "decode message:"):
		return "decode-failed"
	case strings.HasPrefix(err.Error(), "store incoming message:"):
		return "storage-failed"
	default:
		return "processing-failed"
	}
}

func processIncomingEvent(
	event *nostr.Event,
	recipientSK nostr.SecretKey,
	seen *seenSet,
	useNotify bool,
	autoReply bool,
	myIdentity *types.Identity,
	ks *types.KeyStore,
	hooks incomingReceiveHooks,
) (bool, error) {
	if err := messaging.ValidateAgentMessageEvent(event); err != nil {
		return false, fmt.Errorf("classify incoming event: %w", err)
	}
	recipientHex := common.PubKeyToHex(recipientSK.Public())
	matchedRecipient := false
	for _, tag := range event.Tags {
		if len(tag) > 0 && tag[0] == "p" {
			matchedRecipient = tag[1] == recipientHex
		}
	}
	if !matchedRecipient {
		return false, fmt.Errorf("incoming message does not target this identity")
	}
	eventID := hex.EncodeToString(event.ID[:])
	if seen.Has(eventID) {
		return false, nil
	}
	content, isEncrypted, err := messaging.DecodeMessageContent(event, recipientSK)
	if err != nil {
		return false, fmt.Errorf("decode message: %w", err)
	}
	if err := messaging.RejectReservedGroupPayload(content); err != nil {
		outcome, groupErr := acceptReservedGroup(event, recipientSK)
		if groupErr != nil {
			return false, groupErr
		}
		if outcome.handled {
			seen.Add(eventID)
		}
		if !outcome.inserted {
			return false, nil
		}
		emitGroupReceive(hooks, common.EncodeNpub(event.PubKey))
		return true, nil
	}
	first, err := hooks.store(event, myIdentity.Npub, content, isEncrypted)
	if err != nil {
		return false, fmt.Errorf("store incoming message: %w", err)
	}
	// The durable unique write is authoritative across restarts and processes.
	seen.Add(eventID)
	if !first {
		return false, nil
	}

	senderNpub := common.EncodeNpub(event.PubKey)
	senderName := safePrefix(senderNpub, 16) + "..."
	for _, c := range identity.ListContacts(ks) {
		if c.Npub == senderNpub {
			senderName = c.Nickname
			break
		}
	}
	logf := hooks.logf
	if logf == nil {
		logf = func(f string, a ...any) { fmt.Printf(f, a...) }
	}
	var receipt storage.Receipt
	if hooks.classify != nil {
		if receipt, err = hooks.classify(senderNpub, eventID); err != nil {
			// Still shown, but treated as a stranger: no auto-reply.
			logf("\n⚠️  stranger check failed for %s: %v\n", senderName, err)
			receipt = storage.Receipt{Stranger: true}
		}
	}
	switch receipt.Disposition {
	case contact.Suppress, contact.Drop:
		// Stored for the record; neither shown nor notified (no content in the log).
		logf("\n🔇 %s message from %s not shown\n", receipt.Disposition, senderName)
		return true, nil
	case contact.Request:
		senderName = "陌生人请求 / stranger request: " + senderName
	}
	if hooks.hideContent {
		logf("\n📨 New message from %s\n", senderName)
	} else {
		logf("\n📨 New message from %s: %s\n", senderName, common.TruncateString(content, 40))
	}
	if useNotify && hooks.notify != nil {
		hooks.notify("Hyphae - "+senderName, common.TruncateString(content, 100))
	}
	// Auto-reply never answers strangers: two daemons would spend each
	// other's two messages without anyone reading them.
	if !receipt.Stranger && shouldAutoReply(autoReply, true, content) && hooks.reply != nil {
		hooks.reply(senderNpub, content)
	}
	return true, nil
}

func cleanupOutbox() {
	cleanupOutboxWithLogger(nil)
}

func cleanupOutboxWithLogger(logger *daemonLogger) {
	outbox, err := messaging.LoadOutbox()
	if err != nil {
		return
	}
	// Remove entries older than 7 days
	if err := messaging.CleanupOutbox(outbox, 7*24*time.Hour); err != nil {
		logger.printf("   ⚠️  Cleanup outbox: %v\n", err)
	}
}

// preloadRecentSeen primes the in-memory dedup set with event IDs already
// stored in SQLite. StoreIncomingMessageOnce remains the durable authority,
// including when older events fall outside this in-memory cache.
//
// This cache is an optimization; SQLite's unique incoming write handles IDs
// that are not loaded here.
func preloadRecentSeen(seen *seenSet, npub string) {
	preloadRecentSeenWithLogger(seen, npub, nil)
}

func preloadRecentSeenWithLogger(seen *seenSet, npub string, logger *daemonLogger) {
	ids, err := messaging.RecentIncomingEventIDs(npub, maxSeenMessages)
	if err != nil {
		// Non-fatal — worst case we re-notify recent messages once.
		logger.printf("[%s] ⚠️  preload seen: %v\n", time.Now().Format("15:04:05"), err)
		return
	}
	for _, id := range ids {
		seen.Add(id)
	}
}

// isAutoReplyMessage returns true for our own auto-reply convention.
//
// Uses strings.HasPrefix so we cannot match opaque ciphertext or random
// base64 that happens to start with "[". The trailing space is intentional:
// a user message of exactly "[auto-reply]" (no space) is NOT one of ours.
func isAutoReplyMessage(content string) bool {
	return strings.HasPrefix(content, "[auto-reply] ")
}

// shouldAutoReply is the anti-storm gate from watchOneRelay's per-event
// loop, extracted so it can be unit tested without a live relay connection.
// All three conditions matter: the daemon must have --auto-reply enabled,
// the incoming message must have actually been understood (an
// enc=nip44-tagged message that failed to decrypt is NOT eligible --
// replying to opaque ciphertext would itself fail the recipient's prefix
// check and could storm), and the message itself must not already be one of
// our own auto-replies.
func shouldAutoReply(autoReplyEnabled, decryptedOK bool, content string) bool {
	return autoReplyEnabled && decryptedOK && !isAutoReplyMessage(content)
}

// buildAutoReplyText composes the auto-reply body sendAutoReply publishes.
// The "[auto-reply] " prefix is exactly what isAutoReplyMessage checks for
// on the receiving side -- this is the other half of the anti-storm
// contract, so the two must stay in sync (see the round-trip test).
func buildAutoReplyText(nickname, originalContent string) string {
	return fmt.Sprintf("[auto-reply] %s received your message: %s", nickname, common.TruncateString(originalContent, 30))
}

// safePrefix returns s[:n] when len(s) >= n, otherwise s. Avoids the panic
// the previous code would hit if an event ID came back shorter than expected.
func safePrefix(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

func sendAutoReply(ctx context.Context, myIdentity *types.Identity, ks *types.KeyStore, toNpub string, originalContent string, relays []string) {
	result, err := sendAutoReplyWithEncryptor(ctx, myIdentity, ks, toNpub, originalContent, relays, crypto.EncryptMessage)
	for _, line := range autoReplyOutcomeLines(result, err) {
		logDaemonf(ctx, "%s\n", line)
	}
}

func autoReplyOutcomeLines(result messaging.QueuedAgentMessageResult, sendErr error) []string {
	var lines []string
	if result.PublishedTo > 0 {
		lines = append(lines, fmt.Sprintf("🤖 Auto-reply relay ACKs: %d/%d (relay acceptance does not confirm recipient receipt)", result.PublishedTo, result.RelayCount))
	}
	switch {
	case result.QueueStateUnknown:
		lines = append(lines, "   ⚠️  Auto-reply outbox state is unknown")
	case result.Superseded:
		lines = append(lines, "   ⚠️  Auto-reply outbox entry was superseded")
	case result.QueuedForRetry:
		lines = append(lines, "   📝 Auto-reply is queued for retry")
	case result.PublishedTo > 0:
		lines = append(lines, "   ✅ Auto-reply ACK recorded and outbox entry removed")
	case sendErr != nil:
		lines = append(lines, "   ⚠️  Auto-reply was not confirmed queued")
	case result.EventID != "":
		lines = append(lines, "   ⚠️  Auto-reply received no relay ACK and is not queued")
	}
	for _, relay := range result.Relays {
		if !relay.OK && relay.Error != "" {
			lines = append(lines, fmt.Sprintf("   ❌ %s: %s", relay.URL, relay.Error))
		}
	}
	if sendErr != nil {
		if result.EventID == "" {
			lines = append(lines, fmt.Sprintf("   ⚠️  Auto-reply failed: %v", sendErr))
		} else {
			lines = append(lines, fmt.Sprintf("   ⚠️  Auto-reply event %s: %v", result.EventID, sendErr))
		}
	}
	return lines
}

type autoReplyEncryptor func(string, nostr.SecretKey, nostr.PubKey) (string, error)

func buildAutoReplyEvent(myIdentity *types.Identity, senderSK nostr.SecretKey, recipientPK nostr.PubKey, originalContent string, encrypt autoReplyEncryptor) (string, *nostr.Event, error) {
	replyText := buildAutoReplyText(myIdentity.Nickname, originalContent)
	ciphertext, err := encrypt(replyText, senderSK, recipientPK)
	if err != nil {
		return "", nil, fmt.Errorf("encrypt NIP-44 auto-reply: %w", err)
	}
	compressed, err := messaging.CompressText(ciphertext)
	if err != nil {
		return "", nil, fmt.Errorf("compress auto-reply: %w", err)
	}
	var nonce [16]byte
	if _, err := cryptorand.Read(nonce[:]); err != nil {
		return "", nil, fmt.Errorf("generate auto-reply d tag: %w", err)
	}
	dTag, err := messaging.FormatAgentMessageDTag(hex.EncodeToString(nonce[:]))
	if err != nil {
		return "", nil, fmt.Errorf("format auto-reply d tag: %w", err)
	}
	createdAt := nostr.Now()
	event := &nostr.Event{
		CreatedAt: createdAt,
		Kind:      messaging.AgentKind,
		Tags: nostr.Tags{
			{"p", common.PubKeyToHex(recipientPK)},
			{"c", messaging.AgentTag},
			{"z", messaging.CompressTag},
			{"v", messaging.AgentVersion},
			{"d", dTag},
			{"enc", "nip44"},
		},
		Content: compressed,
		PubKey:  senderSK.Public(),
	}
	if err := messaging.ValidateAgentMessageEvent(event); err != nil {
		return "", nil, fmt.Errorf("validate auto-reply tags: %w", err)
	}
	if err := event.Sign(senderSK); err != nil {
		return "", nil, fmt.Errorf("sign auto-reply event: %w", err)
	}
	return replyText, event, nil
}

func sendAutoReplyWithEncryptor(ctx context.Context, myIdentity *types.Identity, ks *types.KeyStore, toNpub string, originalContent string, relays []string, encrypt autoReplyEncryptor) (messaging.QueuedAgentMessageResult, error) {
	mySK, err := identity.GetSecretKey(ks, myIdentity.Nickname)
	if err != nil {
		return messaging.QueuedAgentMessageResult{}, fmt.Errorf("load sender key: %w", err)
	}

	toPK, err := common.ParsePublicKey(toNpub)
	if err != nil {
		return messaging.QueuedAgentMessageResult{}, fmt.Errorf("parse recipient key: %w", err)
	}

	replyText, event, err := buildAutoReplyEvent(myIdentity, mySK, toPK, originalContent, encrypt)
	if err != nil {
		return messaging.QueuedAgentMessageResult{}, err
	}

	if len(relays) == 0 {
		relays = []string{relayconfig.DefaultRelay}
	}
	result, sendErr := messaging.SendQueuedAgentMessage(ctx, event, toNpub, replyText, true, relays, relayDialTimeout)
	if result.PublishedTo > 0 {
		if err := audit.LogAction(myIdentity.Nickname, audit.ActionAutoReplySent, map[string]any{
			"to": toNpub, "relay_acknowledged": true, "relay_acks": result.PublishedTo,
			"relay_count": result.RelayCount, "event_id": result.EventID,
		}); err != nil {
			if sendErr == nil {
				sendErr = fmt.Errorf("audit auto-reply ACK: %w", err)
			} else {
				sendErr = fmt.Errorf("%w; audit auto-reply ACK: %v", sendErr, err)
			}
		}
	}
	return result, sendErr
}
