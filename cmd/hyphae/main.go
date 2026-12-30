package main

import (
	"context"
	"os"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/contract"
	"github.com/iDoris-ai/hyphae/internal/daemon"
	"github.com/iDoris-ai/hyphae/internal/dataroot"
	"github.com/iDoris-ai/hyphae/internal/friend"
	"github.com/iDoris-ai/hyphae/internal/group"
	"github.com/iDoris-ai/hyphae/internal/groupchat"
	"github.com/iDoris-ai/hyphae/internal/health"
	"github.com/iDoris-ai/hyphae/internal/identity"
	"github.com/iDoris-ai/hyphae/internal/intentcli"
	"github.com/iDoris-ai/hyphae/internal/messaging"
	"github.com/iDoris-ai/hyphae/internal/nostr"
	"github.com/iDoris-ai/hyphae/internal/profile"
	"github.com/iDoris-ai/hyphae/internal/serve"
	"github.com/iDoris-ai/hyphae/internal/storage"
	"github.com/iDoris-ai/hyphae/internal/tui"
	"github.com/urfave/cli/v3"
)

var version = "dev"

func main() {
	// messaging.OutboxCmd lives in internal/messaging (not internal/storage)
	// to avoid an import cycle -- internal/messaging already imports
	// internal/storage for the SQLite message store, so internal/storage
	// can't import internal/messaging back. Wiring it into `storage outbox`
	// happens here, at the composition root, which can see both packages.
	storage.StorageCmd.Commands = append(storage.StorageCmd.Commands, messaging.OutboxCmd)

	app := &cli.Command{
		Name:    "hyphae",
		Usage:   "A nostr-based agent communication CLI",
		Version: version,
		Flags: []cli.Flag{
			// Local defaults to false, which makes this flag available to every
			// subcommand — no extra opt-in is needed.
			&cli.BoolFlag{
				Name:  "json",
				Usage: "Machine-readable output: stdout is a JSON envelope, stderr is a JSON error, exit code is semantic (also settable via HYPHAE_OUTPUT=json, or the legacy AGENT_SPEAKER_OUTPUT=json)",
			},
			&cli.StringFlag{
				Name:  "data-dir",
				Usage: "Absolute path of the data directory (keystore, messages.db, relays.json, ...); default ~/.hyphae",
			},
		},
		// The root Before runs first in the command chain, after every flag
		// (including a --data-dir placed after the subcommand) is parsed and
		// before any subcommand hook, flag action or action touches storage.
		Before: func(ctx context.Context, c *cli.Command) (context.Context, error) {
			if c.IsSet("data-dir") {
				if err := dataroot.Set(c.String("data-dir")); err != nil {
					return ctx, common.NewExitError(common.ErrCodeUser, err)
				}
			}
			return ctx, nil
		},
		Commands: []*cli.Command{
			// Nostr base commands
			nostr.KeyCmd,
			nostr.EventCmd,
			nostr.ReqCmd,
			nostr.PublishCmd,
			nostr.DecodeCmd,
			nostr.EncodeCmd,
			nostr.VerifyCmd,
			nostr.RelayCmd,
			// Identity management
			identity.IdentityCmd,
			identity.ContactCmd,
			// Messaging
			messaging.AgentCmd,
			messaging.HistoryCmd,
			// Storage
			storage.StorageCmd,
			// Group Chat
			group.GroupCmd,
			groupchat.Cmd,
			// Agent Profile
			profile.ProfileCmd,
			friend.Cmd,
			intentcli.Cmd,
			health.Cmd,
			// TUI
			tui.TUICmd,
			// Daemon
			daemon.DaemonCmd,
			serve.Cmd,
			contract.Cmd,
		},
	}
	if common.JSONModeFromArgs(os.Args) {
		setJSONUsageErrorHandler(app)
	}

	if err := app.Run(context.Background(), os.Args); err != nil {
		// Scan raw argv rather than trusting any *cli.Command flag state: the
		// failure may have happened before the relevant subcommand's flags
		// were even fully parsed (e.g. a missing required flag), so there's
		// no reliable c.Bool("json") in scope at this point. See
		// JSONModeFromArgs's doc comment for why a value latched earlier via
		// a Before hook doesn't work here.
		os.Exit(common.EmitError(common.JSONModeFromArgs(os.Args), err))
	}
}

// setJSONUsageErrorHandler prevents urfave/cli's usage-error handler from
// writing human-readable usage text before main emits the JSON error envelope.
// OnUsageError is checked on the command that failed, so install it throughout
// the command tree. Human mode keeps the library's default behavior.
func setJSONUsageErrorHandler(cmd *cli.Command) {
	cmd.OnUsageError = func(_ context.Context, _ *cli.Command, err error, _ bool) error {
		return err
	}
	for _, child := range cmd.Commands {
		setJSONUsageErrorHandler(child)
	}
}
