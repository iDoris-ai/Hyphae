package intentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sort"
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
			// The store keeps records compacted; compare and save them the same way.
			if cb := new(bytes.Buffer); json.Compact(cb, raw) == nil {
				raw = cb.Bytes()
			}
			rec, err := intent2.ParseRecord(raw)
			if err != nil {
				return userErr(err)
			}
			if err := rec.Validate(nowFn()); err != nil {
				return userErr(fmt.Errorf("record does not validate: %w", err))
			}
			if err := checkPublishable(rec, e.meHex); err != nil {
				return userErr(err)
			}
			// A stored card for this iid is only ever re-sent as the same
			// signed event (01 §3.4); a changed record needs withdraw + new iid.
			var card *nostr.Event
			if prev, err := LoadRecord(e.sk, rec.IID); err == nil && len(prev.Event) > 0 {
				if prev.Withdrawn > 0 { // re-sending it would bring a withdrawn card back where the tombstone expired
					return userErr(fmt.Errorf("iid %s was withdrawn; publish it with a new iid", rec.IID))
				}
				if !sameRecordJSON(prev.Record, raw) {
					return userErr(fmt.Errorf("iid %s is already published with a different record; withdraw it and publish with a new iid", rec.IID))
				}
				card = new(nostr.Event)
				if err := json.Unmarshal(prev.Event, card); err != nil {
					return err
				}
			} else if err != nil && !os.IsNotExist(err) {
				return err
			}
			body := CardBody(rec) // the store's projection, so SaveRecord's check matches
			body["via"] = "human" // sent only after the person's `yes` at the terminal below (01 §3.2)
			// HUMAN GATE (decision 6): publish needs a person at the terminal.
			if _, err := humanGate(showPublishGate(rec, body), nil); err != nil {
				return err
			}
			if card == nil {
				at := nowFn() // the card's created_at, checked against the tombstone window
				if rec.ExpiresAt-at <= tombstoneTTL {
					return userErr(fmt.Errorf("expires_at must be more than %ds away: a shorter card reads as withdrawn", tombstoneTTL))
				}
				// Claim the iid before signing: a second publisher (or a different
				// record under it) is refused here and nothing is signed or sent.
				if err := ReserveIID(e.sk, raw, nowFn()); err != nil {
					return userErr(err)
				}
				plain, err := json.Marshal(body)
				if err != nil {
					return err
				}
				if card, err = BuildCard(e.skHex, rec.IID, plain, rec.Category, rec.ExpiresAt, nostr.Timestamp(at)); err != nil {
					return userErr(err)
				}
				opened, err := OpenCard(card)
				if err != nil {
					return err
				}
				if _, err := intent2.Parse(opened); err != nil {
					return userErr(fmt.Errorf("self-check: %w", err))
				}
				rawCard, err := json.Marshal(card)
				if err != nil {
					return err
				}
				// Saved before it goes out, so a crash cannot leave a live card
				// that this device cannot route responds for.
				if err := SaveRecord(e.sk, raw, rawCard); err != nil {
					return err
				}
			}
			// Rechecked after the gate: a withdraw may have run while it waited.
			if now, err := LoadRecord(e.sk, rec.IID); err == nil && now.Withdrawn > 0 {
				return userErr(fmt.Errorf("iid %s was withdrawn; publish it with a new iid", rec.IID))
			}
			ok, err := publishFn(ctx, e.relays, *card)
			if err != nil {
				return netErr(fmt.Errorf("%w (card %s is saved; run publish again to resend it)", err, card.ID.Hex()))
			}
			out := map[string]any{"intent": card.ID.Hex(), "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("published intent %s to %d relay(s)\n", card.ID.Hex(), len(ok))
			})
			return nil
		},
	}
}

// showPublishGate is the publish human gate: the approved summary, every
// public field and need that will be published, the fields that stay on
// device, the mandate, and the expiry.
func showPublishGate(rec *intent2.Record, body map[string]any) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 发布意图 (publish intent) — 请人核对后输入 yes ===")
		fmt.Fprintf(gateOut, "场景 category: %s pv %d  角色 role: %s\n", rec.Category, rec.PV, orDash(rec.Role))
		fmt.Fprintf(gateOut, "一句话 summary: %s\n", cleanText(rec.Summary))
		fmt.Fprintf(gateOut, "过期 expires_at: %d (%s)\n", rec.ExpiresAt, time.Unix(rec.ExpiresAt, 0).Format("2006-01-02 15:04:05"))
		if w := rec.Window; w != nil {
			fmt.Fprintf(gateOut, "时间窗口 window: %d..%d\n", w.From, w.To)
		}
		if rec.Area != "" || rec.Geo != "" {
			fmt.Fprintf(gateOut, "地区 area: %s  geo: %s\n", orDash(cleanText(rec.Area)), orDash(rec.Geo))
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
		for _, n := range rec.Need {
			if n.Tier != "public" {
				stay = append(stay, "need:"+n.K)
			}
		}
		for _, p := range rec.Pref {
			stay = append(stay, "pref:"+p.K)
		}
		sort.Strings(stay)
		fmt.Fprintf(gateOut, "绝不上线 match_only/private/inferred: %v\n", stay)
		m := rec.Mandate
		fmt.Fprintf(gateOut, "授权 mandate: auto=%s limits=%s (底价/上限不上线)\n", m.Auto, mustJSON(m.Limits))
		fmt.Fprintf(gateOut, "同时会话上限 peers=%d  每会话提案上限 proposals=%d  只限好友 friends_only=%v  (体验版不检查 chain=%v min_score=%d)\n",
			m.Peers, m.Proposals, m.Gate.FriendsOnly, m.Gate.Chain, m.Gate.MinScore)
		fmt.Fprintf(gateOut, "完整卡片 card: %s\n", mustJSON(body))
		fmt.Fprintln(gateOut, "请确认 summary 等公开文字里没有电话、微信、住址、证件号等敏感信息（协议拦不住自由文本）。")
	}
}

// checkPublishable refuses a record signed by someone else, and a public need
// on a sensitive, reveal-only or unknown key: its value would be on the card
// (01 §4.7, 02 §1, §4).
func checkPublishable(rec *intent2.Record, meHex string) error {
	if pk, err := common.ParsePublicKey(rec.Principal.Key); err != nil || pk.Hex() != meHex {
		return fmt.Errorf("principal.key is not the --as identity")
	}
	sc, _ := intent2.Lookup(rec.Category, rec.PV)
	for _, n := range rec.Need {
		if sp, ok := sc.Fields[n.K]; n.Tier == "public" && (!ok || sp.Sensitive || sp.RevealOnly || sp.Widest != "public") {
			return fmt.Errorf("need %q cannot be public: its field may not be public", n.K)
		}
	}
	return nil
}

// sameRecordJSON compares two JSON documents by value (key order and spacing ignored).
func sameRecordJSON(a, b []byte) bool {
	decode := func(raw []byte) (any, error) {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		var v any
		return v, dec.Decode(&v)
	}
	va, ea := decode(a)
	vb, eb := decode(b)
	return ea == nil && eb == nil && reflect.DeepEqual(va, vb)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
