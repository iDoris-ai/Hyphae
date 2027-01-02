package nostr

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"fiatjaf.com/nostr"
	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/relayconfig"
	"github.com/urfave/cli/v3"
)

var relayInfoURLArg string

var RelayCmd = &cli.Command{
	Name: "relay", Usage: "Manage relay settings and test connections",
	Commands: []*cli.Command{
		{Name: "list", Usage: "List configured relays", Action: relayList},
		{Name: "set", Usage: "Replace the configured relay list", Flags: []cli.Flag{
			&cli.StringSliceFlag{Name: "relay", Aliases: []string{"r"}, Usage: "Relay URL (repeatable)"},
		}, Action: relaySet},
		{
			Name: "info", Usage: "Test a bounded WebSocket connection",
			Arguments: []cli.Argument{&cli.StringArg{Name: "relay_url", Destination: &relayInfoURLArg}},
			Flags:     []cli.Flag{&cli.IntFlag{Name: "timeout", Usage: "Connection timeout in seconds", Value: 5}},
			Action:    relayInfo,
		},
	},
}

func relayList(ctx context.Context, c *cli.Command) error {
	result, err := RelayListData()
	if err != nil {
		return err
	}
	common.Emit(common.JSONMode(c), result, func() {
		fmt.Printf("Relays (%s):\n", result.Source)
		for _, url := range result.Relays {
			fmt.Println("  " + url)
		}
	})
	return nil
}

func relaySet(ctx context.Context, c *cli.Command) error {
	result, err := RelaySetData(c.StringSlice("relay"))
	if err != nil {
		return err
	}
	common.Emit(common.JSONMode(c), result, func() { fmt.Printf("Saved %d relay(s)\n", len(result.Relays)) })
	return nil
}

func relayInfo(ctx context.Context, c *cli.Command) error {
	data, err := RelayInfoData(ctx, relayInfoURLArg, c.Int("timeout"))
	if err != nil {
		return err
	}
	common.Emit(common.JSONMode(c), data, func() { fmt.Printf("Connected to %s\n", data["url"]) })
	return nil
}

// RelayListData is the `relay list --json` data.
func RelayListData() (relayconfig.Resolution, error) {
	r, err := relayconfig.New()
	if err != nil {
		return relayconfig.Resolution{}, err
	}
	result, err := r.Resolve(nil)
	if err != nil {
		return result, common.NewExitError(common.ErrCodeOther, fmt.Errorf("relay configuration: %w", err))
	}
	return result, nil
}

// RelaySetData replaces the relay list and returns the `relay set --json` data.
func RelaySetData(urls []string) (relayconfig.Resolution, error) {
	r, err := relayconfig.New()
	if err != nil {
		return relayconfig.Resolution{}, err
	}
	if err := relayconfig.Validate(urls); err != nil {
		return relayconfig.Resolution{}, common.NewExitError(common.ErrCodeUser, err)
	}
	if err := r.Set(urls); err != nil {
		return relayconfig.Resolution{}, common.NewExitError(common.ErrCodeOther, fmt.Errorf("save relay configuration: %w", err))
	}
	return relayconfig.Resolution{Relays: urls, Source: "config"}, nil
}

// RelayInfoData probes url (the first configured relay when empty) and
// returns the `relay info --json` data.
func RelayInfoData(ctx context.Context, url string, seconds int) (map[string]any, error) {
	if url == "" {
		result, err := RelayListData()
		if err != nil {
			return nil, err
		}
		url = result.Relays[0]
	} else if err := relayconfig.Validate([]string{url}); err != nil {
		return nil, common.NewExitError(common.ErrCodeUser, err)
	}
	if seconds <= 0 || int64(seconds) > math.MaxInt64/int64(time.Second) {
		return nil, common.NewExitError(common.ErrCodeUser, errors.New("timeout must be a positive number of seconds within range"))
	}
	probeCtx, cancel := context.WithTimeout(ctx, time.Duration(seconds)*time.Second)
	defer cancel()
	if err := ProbeRelay(probeCtx, url); err != nil {
		return nil, common.NewExitError(common.ErrCodeNetwork, fmt.Errorf("failed to connect: %w", err))
	}
	return map[string]any{"url": url, "connected": true}, nil
}

// ProbeRelay opens and closes one WebSocket connection to url; ctx bounds it.
// Shared by `relay info` and `health`.
func ProbeRelay(ctx context.Context, url string) error {
	relay, err := nostr.RelayConnect(ctx, url, nostr.RelayOptions{})
	if relay != nil {
		defer relay.Close()
	}
	return err
}
