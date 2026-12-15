package intentcli

import (
	"context"
	"fmt"
	"time"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func findCmd() *cli.Command {
	return &cli.Command{
		Name:  "find",
		Usage: "EXPERIMENTAL: list public intent cards of one category (expired dropped)",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "category", Usage: "Scenario category, e.g. trade", Required: true},
			&cli.IntFlag{Name: "limit", Usage: "Most cards to fetch", Value: 20},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			limit := c.Int("limit")
			if limit < 1 || limit > 100 {
				return userErr(fmt.Errorf("--limit must be 1..100"))
			}
			category := c.String("category")
			timeout := time.Duration(c.Int("timeout")) * time.Second
			events, failed := fetchFn(ctx, e.relays, CardFilter(category, limit), timeout)
			now := nowFn()
			cards := []map[string]any{}
			for i := range events {
				ev := &events[i]
				opened, err := OpenCard(ev)
				if err != nil {
					continue
				}
				msg, err := intent2.Parse(opened)
				if err != nil {
					continue
				}
				b, ok := msg.Body.(*intent2.Intent)
				if !ok || b.ExpiresAt <= now {
					continue // drop expired
				}
				entry := map[string]any{
					"id": opened.ID, "author": npubOf(opened.Author), "summary": b.Summary,
					"offer": offerMap(b.Offer), "need": needTriples(b.Need), "expires_at": b.ExpiresAt,
				}
				if b.Role != nil {
					entry["role"] = *b.Role
				}
				cards = append(cards, entry)
			}
			out := map[string]any{"cards": cards, "failed_relays": failed}
			common.Emit(e.jsonMode, out, func() {
				if len(cards) == 0 {
					fmt.Println("No intent cards found.")
				}
				for _, cd := range cards {
					fmt.Printf("%s  %s  role=%v  %s  expires_at=%d\n", cd["id"], cd["author"], cd["role"], cd["summary"], cd["expires_at"])
					fmt.Printf("    offer: %s\n    need: %s\n", mustJSON(cd["offer"]), mustJSON(cd["need"]))
				}
			})
			return nil
		},
	}
}

func offerMap(v intent2.Values) map[string]any {
	out := map[string]any{}
	for k, val := range v {
		out[k] = val
	}
	return out
}

func needTriples(n intent2.Needs) [][3]any {
	out := make([][3]any, 0, len(n))
	for _, t := range n {
		out = append(out, [3]any{t.Key, t.Op, t.Val})
	}
	return out
}

func npubOf(hex string) string {
	pk, err := common.ParsePublicKey(hex)
	if err != nil {
		return hex
	}
	return common.EncodeNpub(pk)
}
