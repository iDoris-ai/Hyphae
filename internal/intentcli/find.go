package intentcli

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

var categoryRE = regexp.MustCompile(`^[a-z0-9-]{1,32}$`)

func findCmd() *cli.Command {
	return &cli.Command{
		Name:  "find",
		Usage: "EXPERIMENTAL: list public intent cards of one category (expired and replaced versions dropped)",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "category", Usage: "Scenario category, e.g. trade", Required: true},
			&cli.IntFlag{Name: "limit", Usage: "Most cards to list", Value: 20},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnvWith(c, false)
			if err != nil {
				return err
			}
			limit, category, secs := c.Int("limit"), c.String("category"), c.Int("timeout")
			if limit < 1 || limit > 100 || secs < 1 || secs > 120 || !categoryRE.MatchString(category) {
				return userErr(fmt.Errorf("want --limit 1..100, --timeout 1..120 and a category of 1-32 a-z0-9-"))
			}
			events, failed := fetchFn(ctx, e.relays, CardFilter(category, 100), time.Duration(secs)*time.Second)
			if len(failed) > 0 && len(failed) >= len(e.relays) {
				return netErr(fmt.Errorf("every relay failed: %v", failed))
			}
			now := nowFn()
			// NIP-33: the newest signed version per author + d wins, even if it is
			// expired or unreadable (then the card is gone, not its old version).
			latest := map[string]*nostr.Event{}
			skipped := 0
			for i := range events {
				ev := &events[i]
				if _, err := OpenCard(ev); err != nil || int64(ev.CreatedAt) > now+social.MaxClockSkew {
					skipped++
					continue
				}
				coord := ev.PubKey.Hex() + "/" + ev.Tags.GetD()
				if old, ok := latest[coord]; !ok || newer(ev, old) {
					latest[coord] = ev
				}
			}
			picked := make([]*nostr.Event, 0, len(latest))
			for _, ev := range latest {
				if liveCard(ev, category, now) != nil {
					picked = append(picked, ev)
				} else {
					skipped++
				}
			}
			sort.Slice(picked, func(i, j int) bool { return newer(picked[i], picked[j]) })
			cards := []map[string]any{}
			for _, ev := range picked[:min(limit, len(picked))] {
				b := liveCard(ev, category, now)
				entry := map[string]any{"id": ev.ID.Hex(), "author": npubOf(ev.PubKey.Hex()), "category": b.Category,
					"pv": b.PV, "summary": b.Summary, "offer": offerMap(b.Offer), "need": needTriples(b.Need), "expires_at": b.ExpiresAt}
				if b.Role != nil {
					entry["role"] = *b.Role
				}
				if b.Window != nil {
					entry["window"] = b.Window
				}
				if b.Area != nil {
					entry["area"] = *b.Area
				}
				if b.Geo != nil {
					entry["geo"] = *b.Geo
				}
				if b.Party != nil {
					entry["party"] = b.Party
				}
				cards = append(cards, entry)
			}
			out := map[string]any{"cards": cards, "failed_relays": failed, "skipped": skipped}
			common.Emit(e.jsonMode, out, func() {
				if len(failed) > 0 {
					fmt.Fprintf(os.Stderr, "warning: some relays failed, the list may be incomplete: %v\n", failed)
				}
				if len(cards) == 0 {
					fmt.Println("No intent cards found.")
				}
				for _, cd := range cards {
					role := ""
					for _, k := range []string{"role", "window", "area", "geo", "party"} {
						if v, ok := cd[k]; ok {
							role += fmt.Sprintf("%s=%s  ", k, mustJSON(v))
						}
					}
					fmt.Printf("%s  %s  %s%s  expires_at=%d\n", cd["id"], cd["author"], role, cleanText(fmt.Sprint(cd["summary"])), cd["expires_at"])
					fmt.Printf("    offer: %s\n    need: %s\n", mustJSON(cd["offer"]), mustJSON(cd["need"]))
				}
			})
			return nil
		},
	}
}

// liveCard returns the card's intent body, or nil when the card is malformed,
// dated in the future, of another category or an unsupported scenario, fails
// its dictionary (Scenario.CheckCard: offer and need keys and values, geo cap), or
// expired by its body or its NIP-40 expiration tag (which must match the body),
// or a withdrawal tombstone.
func liveCard(ev *nostr.Event, category string, now int64) *intent2.Intent {
	opened, err := OpenCard(ev)
	if err != nil || opened.CreatedAt > now+social.MaxClockSkew {
		return nil
	}
	msg, err := intent2.Parse(opened)
	if err != nil {
		return nil
	}
	b, ok := msg.Body.(*intent2.Intent)
	// Exactly expires_at is still valid, as in a session; a card that expires
	// at most tombstoneTTL after its created_at is a withdrawal tombstone (01 §3.4).
	if !ok || b.ExpiresAt < now || b.ExpiresAt <= opened.CreatedAt+tombstoneTTL || b.Category != category {
		return nil
	}
	if sc, ok := intent2.Lookup(b.Category, b.PV); !ok || sc.CheckCard(b) != nil {
		return nil
	}
	var exp []string
	for _, t := range ev.Tags {
		if len(t) >= 2 && t[0] == "expiration" {
			exp = append(exp, t[1])
		}
	}
	if len(exp) != 1 || exp[0] != strconv.FormatInt(b.ExpiresAt, 10) || ev.Tags.Find("t") == nil || ev.Tags.Find("t")[1] != category {
		return nil
	}
	return b
}

// newer orders card versions: later created_at first, then the lower id.
func newer(a, b *nostr.Event) bool {
	return a.CreatedAt > b.CreatedAt || a.CreatedAt == b.CreatedAt && a.ID.Hex() < b.ID.Hex()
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
