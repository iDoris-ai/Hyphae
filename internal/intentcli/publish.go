package intentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func publishCmd() *cli.Command {
	return &cli.Command{
		Name:      "publish",
		Usage:     "EXPERIMENTAL: validate a record, get a human `yes` at the terminal, publish the intent card",
		ArgsUsage: "",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "file", Usage: "Intent record JSON file", Required: true},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			raw, err := os.ReadFile(c.String("file"))
			if err != nil {
				return userErr(err)
			}
			rec, err := intent2.ParseRecord(raw)
			if err != nil {
				return userErr(err)
			}
			if err := rec.Validate(nowFn()); err != nil {
				return userErr(fmt.Errorf("record does not validate: %w", err))
			}
			body := intentBody(rec)
			plain, err := json.Marshal(body)
			if err != nil {
				return err
			}
			// HUMAN GATE (decision 6): publish needs a person at the terminal.
			if _, err := humanGate(showPublishGate(rec, body), nil); err != nil {
				return err
			}
			card, err := BuildCard(e.skHex, rec.IID, plain, rec.Category, rec.ExpiresAt, nostr.Timestamp(nowFn()))
			if err != nil {
				return userErr(err)
			}
			opened, err := OpenCard(card)
			if err != nil {
				return err
			}
			if _, err := intent2.Parse(opened); err != nil {
				return userErr(fmt.Errorf("self-check: %w", err))
			}
			ok, err := publishFn(ctx, e.relays, *card)
			if err != nil {
				return netErr(err)
			}
			rawCard, err := json.Marshal(card)
			if err != nil {
				return err
			}
			if err := SaveRecord(e.meHex, raw, rawCard); err != nil {
				return err
			}
			out := map[string]any{"intent": card.ID.Hex(), "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("published intent %s to %d relay(s)\n", card.ID.Hex(), len(ok))
			})
			return nil
		},
	}
}

// intentBody projects a record into the public intent body: only public,
// non-inferred fields and public need triples go on line (01 §3.2).
func intentBody(rec *intent2.Record) map[string]any {
	body := map[string]any{"v": 2, "type": "intent", "category": rec.Category, "pv": rec.PV,
		"summary": rec.Summary, "expires_at": rec.ExpiresAt, "via": "agent"}
	if rec.Role != "" {
		body["role"] = rec.Role
	}
	if rec.Window != nil {
		body["window"] = rec.Window
	}
	if rec.Area != "" {
		body["area"] = rec.Area
	}
	if rec.Geo != "" {
		body["geo"] = rec.Geo
	}
	if rec.Party != nil {
		body["party"] = rec.Party
	}
	offer, need := rec.Card()
	if len(offer) > 0 {
		body["offer"] = offer
	}
	if len(need) > 0 {
		body["need"] = need
	}
	return body
}

// showPublishGate is the publish human gate: the approved summary, every
// public field and need that will be published, the fields that stay on
// device, the mandate, and the expiry.
func showPublishGate(rec *intent2.Record, body map[string]any) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 发布意图 (publish intent) — 请人核对后输入 yes ===")
		fmt.Fprintf(gateOut, "场景 category: %s pv %d  角色 role: %s\n", rec.Category, rec.PV, orDash(rec.Role))
		fmt.Fprintf(gateOut, "一句话 summary: %s\n", rec.Summary)
		fmt.Fprintf(gateOut, "过期 expires_at: %d (%s)\n", rec.ExpiresAt, time.Unix(rec.ExpiresAt, 0).Format("2006-01-02 15:04:05"))
		if w := rec.Window; w != nil {
			fmt.Fprintf(gateOut, "时间窗口 window: %d..%d\n", w.From, w.To)
		}
		if rec.Area != "" {
			fmt.Fprintf(gateOut, "地区 area: %s  geo: %s\n", rec.Area, orDash(rec.Geo))
		}
		if p := rec.Party; p != nil {
			fmt.Fprintf(gateOut, "人数 party: %d..%d\n", p.Min, p.Max)
		}
		offer, need := rec.Card()
		fmt.Fprintf(gateOut, "将公开的字段 offer: %s\n", mustJSON(offer))
		fmt.Fprintf(gateOut, "将公开的硬约束 need: %s\n", mustJSON(need))
		stay := []string{}
		for k, fd := range rec.Offer {
			if fd.Tier != "public" || fd.Src == "inferred" {
				stay = append(stay, fmt.Sprintf("%s(tier=%s reveal=%s src=%s)", k, fd.Tier, orDash(fd.Reveal), fd.Src))
			}
		}
		fmt.Fprintf(gateOut, "绝不上线 match_only/private/inferred: %v\n", stay)
		fmt.Fprintf(gateOut, "授权 mandate: auto=%s limits=%s (底价/上限不上线)\n", rec.Mandate.Auto, mustJSON(rec.Mandate.Limits))
		_ = body
	}
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
