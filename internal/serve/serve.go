// Package serve implements `hyphae serve`, the resident loopback HTTP service
// that Agent24's generic loader starts and supervises.
package serve

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/daemon"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/keychain"
	"github.com/urfave/cli/v3"
)

// HTTPContractVersion is the version of the HTTP contract `hyphae serve`
// speaks, reported by GET /health. It is separate from the CLI contract
// (internal/contract), which versions commands and flags.
// 2.1: /v1/inbox order and before; 401 only for the bearer (password checks
// are 403); 409 no_identity, 404 identity_not_found, 409 for a duplicate contact.
const HTTPContractVersion = "2.1"

const (
	maxSecretLen    = 4096
	shutdownTimeout = 5 * time.Second
)

// secretTimeout bounds the wait for the launch secret.
var secretTimeout = 10 * time.Second

// Cmd is `hyphae serve`.
var Cmd = &cli.Command{
	Name:  "serve",
	Usage: "Run the resident loopback HTTP service (127.0.0.1 only; requires --data-dir)",
	Flags: []cli.Flag{
		&cli.IntFlag{Name: "port", Usage: "TCP port to listen on at 127.0.0.1 (1-65535)", Required: true},
		&cli.BoolFlag{Name: "launch-secret-stdin", Usage: "Read a bearer secret (one line) from stdin; every path except /health then requires it"},
	},
	Action: func(ctx context.Context, c *cli.Command) error {
		port := c.Int("port")
		if port < 1 || port > 65535 {
			return common.NewExitError(common.ErrCodeUser, fmt.Errorf("--port must be between 1 and 65535, got %d", port))
		}
		if !c.IsSet("data-dir") {
			return common.NewExitError(common.ErrCodeUser, errors.New("serve requires --data-dir"))
		}
		// Catch TERM/INT before any slow step so a stop during startup
		// still releases the lock through the normal return path.
		ctx, stop := signal.NotifyContext(ctx, syscall.SIGTERM, syscall.SIGINT)
		defer stop()

		var secret string
		if c.Bool("launch-secret-stdin") {
			s, err := readSecret(ctx, os.Stdin, secretTimeout)
			if err != nil {
				if ctx.Err() != nil {
					return nil // stopped before starting: a clean exit
				}
				return common.NewExitError(common.ErrCodeUser, err)
			}
			secret = s
		}
		return run(ctx, port, secret, c.Root())
	},
}

// run holds the lock, listens, serves until ctx is done, then shuts down.
// The listener opens only after the data directory and lock are ready, so
// any 2xx from /health means the service is ready. The keystore is unlocked
// in the background; readiness does not depend on it.
func run(ctx context.Context, port int, secret string, root *cli.Command) error {
	lock, err := daemon.AcquireHomeLock()
	if err != nil {
		if errors.Is(err, daemon.ErrHomeLocked) {
			return common.NewExitError(common.ErrCodeWriteConflict, fmt.Errorf("data directory is in use by another hyphae daemon or serve: %w", err))
		}
		return fmt.Errorf("acquire data directory lock: %w", err)
	}
	defer lock.Close()
	if ctx.Err() != nil {
		return nil // stopped before listening: never report ready
	}
	pending := false // a pending first-start migration keeps the keystore locked
	if dir, err := dataroot.Dir(); err == nil {
		pending = migrateLegacy(dir) // before the keystore is read and before listening
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			err = fmt.Errorf("%s is already in use", addr)
		}
		return common.NewExitError(common.ErrCodeNetwork, err)
	}
	dir, err := dataroot.Dir()
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("resolve data directory: %w", err)
	}
	v := newVault(keychain.Login(), keychain.Account(dir))
	// The daemon's loops run on the unlocked keystore and stop before the
	// lock is released (deferred calls run last-in, first-out).
	loopsCtx, stopLoops := context.WithCancel(context.Background())
	l := startLoops(loopsCtx, v.copyUnlocked)
	defer func() { stopLoops(); l.wait() }()
	v.onIdentity = l.offer
	// Take mu before serving so a /v1/unlock waits for the automatic unlock.
	// Before the deferred lock release, close the vault under mu so no
	// request touches the keystore after a successor may hold the lock; the
	// wait is bounded because a CLI writer can hold the keystore flock.
	v.mu.Lock()
	// Set before the server starts so no write request slips past the gate.
	v.migrating.Store(pending)
	go func() {
		defer v.mu.Unlock()
		if pending {
			v.pending = true
			v.reason = "the first-start migration of the old data is pending; restart serve once the old hyphae daemon has stopped"
			return
		}
		v.autoUnlockLocked()
	}()
	defer func() {
		closed := make(chan struct{})
		go func() { v.mu.Lock(); v.closed = true; v.mu.Unlock(); close(closed) }()
		select {
		case <-closed:
		case <-time.After(shutdownTimeout):
		}
	}()
	h := newHandler(port, secret, root.Version, v)
	h.root = root
	// Requests run off the vault mutex (a send publishes for up to 5 s per
	// relay); cancelRequests stops those still running after the shutdown wait.
	reqCtx, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	srv := &http.Server{
		Handler:           h,
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
		// Route "OPTIONS *" through the handler (Host guard, auth) instead
		// of net/http's built-in 200.
		DisableGeneralOptionsHandler: true,
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()

	select {
	case err := <-serveErr:
		cancelRequests()
		_ = srv.Close()
		h.inflight.Wait()
		return fmt.Errorf("serve %s: %w", addr, err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		cancelRequests()
		_ = srv.Close()
	}
	// Serve closes the listener before it returns; wait for that so the
	// port is free before the deferred lock release lets a successor start.
	<-serveErr
	_ = ln.Close()
	// Close does not wait for handlers; no request may write after the lock
	// is released.
	h.inflight.Wait()
	return nil
}

// readSecret reads one line from r and gives up after timeout or when ctx
// is done.
func readSecret(ctx context.Context, r io.Reader, timeout time.Duration) (string, error) {
	type result struct {
		s   string
		err error
	}
	done := make(chan result, 1)
	go func() { s, err := readLine(r); done <- result{s, err} }()
	select {
	case res := <-done:
		return res.s, res.err
	case <-ctx.Done():
		return "", errors.New("stopped while waiting for the launch secret on stdin")
	case <-time.After(timeout):
		return "", fmt.Errorf("timed out after %s waiting for the launch secret on stdin", timeout)
	}
}

// readLine reads byte by byte so nothing past the newline is consumed. A
// final line without a newline is accepted at EOF; one trailing \r is dropped.
func readLine(r io.Reader) (string, error) {
	var line []byte
	var b [1]byte
	for {
		n, err := r.Read(b[:])
		if (n == 1 && b[0] == '\n') || (n == 0 && err == io.EOF) {
			break
		}
		if n == 0 && err != nil {
			return "", fmt.Errorf("read launch secret from stdin: %w", err)
		}
		line = append(line, b[:n]...)
		if len(line) > maxSecretLen+1 { // +1 leaves room for a trailing \r
			return "", fmt.Errorf("launch secret is longer than %d bytes", maxSecretLen)
		}
	}
	line = bytes.TrimSuffix(line, []byte("\r"))
	if len(line) == 0 {
		return "", errors.New("launch secret on stdin is empty")
	}
	if len(line) > maxSecretLen {
		return "", fmt.Errorf("launch secret is longer than %d bytes", maxSecretLen)
	}
	return string(line), nil
}
