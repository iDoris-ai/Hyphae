package intentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func respondCmd() *cli.Command {
	return &cli.Command{
		Name:      "respond",
		Usage:     "EXPERIMENTAL: respond to an intent card with fields picked from your own record",
		ArgsUsage: "<intent event id>",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "file", Usage: "Your intent record JSON file", Required: true},
			&cli.StringSliceFlag{Name: "fields", Usage: "Record keys to disclose at r0, comma-separated", Required: true},
			&cli.StringSliceFlag{Name: "ask", Usage: "Keys to ask the peer for, comma-separated"},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			want := c.Args().First()
			if !social.ValidHex32(want) {
				return userErr(fmt.Errorf("want an intent event id, got %q", want))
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
			events, _ := fetchFn(ctx, e.relays, CardFilter(rec.Category, 100), time.Duration(c.Int("timeout"))*time.Second)
			var card *nostr.Event
			var opened social.Envelope
			var intent *intent2.Intent
			for i := range events {
				if events[i].ID.Hex() != want {
					continue
				}
				env, err := OpenCard(&events[i])
				if err != nil {
					return err
				}
				msg, err := intent2.Parse(env)
				if err != nil {
					return userErr(err)
				}
				b, ok := msg.Body.(*intent2.Intent)
				if !ok || b.ExpiresAt <= nowFn() {
					return userErr(fmt.Errorf("intent card %s is expired", want))
				}
				card, opened, intent = &events[i], env, b
				break
			}
			if intent == nil {
				return userErr(fmt.Errorf("no live intent card with id %s", want))
			}
			if intent.Category != rec.Category || intent.PV != rec.PV {
				return userErr(fmt.Errorf("card is %s pv %d, record is %s pv %d",
					intent.Category, intent.PV, rec.Category, rec.PV))
			}
			if sc := scenarioOf(rec); len(sc.Roles) > 0 {
				if intent.Role == nil || rec.Role == "" || *intent.Role == rec.Role {
					return userErr(fmt.Errorf("scenario %s needs the opposite role (card %v, record %q)",
						rec.Category, intent.Role, rec.Role))
				}
			}
			fields, err := fieldsFromRecord(rec, c.StringSlice("fields"), "r0")
			if err != nil {
				return userErr(err)
			}
			ask := c.StringSlice("ask")
			if err := validAsk(ask); err != nil {
				return userErr(err)
			}
			// The responder has no card of its own: store the record as-is.
			if err := SaveRecordOnly(e.meHex, raw); err != nil {
				return err
			}
			rawCard, err := json.Marshal(card)
			if err != nil {
				return err
			}
			f := SessionFile{Intent: rawCard, IntentObservedAt: nowFn(), Side: 1,
				Peer: opened.Author, Responder: e.meHex, IID: rec.IID}
			if err := SaveSession(e.meHex, f); err != nil {
				return err
			}
			key := intent2.Key{Intent: want, Responder: e.meHex}
			_, sess, err := loadSessionState(e.meHex, key)
			if err != nil {
				return err
			}
			body := map[string]any{"v": 2, "type": "respond", "intent": want, "fields": fields, "via": "agent"}
			if len(ask) > 0 {
				body["ask"] = ask
			}
			id, ok, err := e.send(ctx, key, sess, opened.Author, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("responded to %s, session %s, message %s\n", want, sessionName(key), id)
			})
			return nil
		},
	}
}

func discloseCmd() *cli.Command {
	return &cli.Command{
		Name:      "disclose",
		Usage:     "EXPERIMENTAL: disclose fields at the next round (my last round + 1, <= 4)",
		ArgsUsage: "<session>",
		Flags: append(baseFlags(),
			&cli.StringSliceFlag{Name: "fields", Usage: "Record keys to disclose, comma-separated", Required: true},
			&cli.StringSliceFlag{Name: "ask", Usage: "Keys to ask the peer for, comma-separated"},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			key, f, err := sessionRef(e.meHex, c.Args().First())
			if err != nil {
				return err
			}
			rec, err := recordOf(e.meHex, f)
			if err != nil {
				return err
			}
			_, sess, err := loadSessionState(e.meHex, key)
			if err != nil {
				return err
			}
			last := myRound(f, e.meHex)
			round := last + 1
			if round > intent2.MaxRound {
				return userErr(fmt.Errorf("rounds exhausted (my last round %d)", last))
			}
			fields, err := fieldsFromRecord(rec, c.StringSlice("fields"), "r"+strconv.Itoa(round))
			if err != nil {
				return userErr(err)
			}
			ask := c.StringSlice("ask")
			if err := validAsk(ask); err != nil {
				return userErr(err)
			}
			body := map[string]any{"v": 2, "type": "disclose", "intent": key.Intent, "round": round, "fields": fields}
			if len(ask) > 0 {
				body["ask"] = ask
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "round": round, "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("disclosed round %d in session %s, message %s\n", round, sessionName(key), id)
			})
			return nil
		},
	}
}

func declineCmd() *cli.Command {
	return &cli.Command{
		Name:      "decline",
		Usage:     "EXPERIMENTAL: decline a session with a code (and optional reason)",
		ArgsUsage: "<session>",
		Flags: append(baseFlags(),
			&cli.StringFlag{Name: "code", Usage: "no_fit terms human safety busy timeout", Required: true},
			&cli.StringFlag{Name: "reason", Usage: "Free text (never sent for no_fit on sensitive grounds)"},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			key, f, err := sessionRef(e.meHex, c.Args().First())
			if err != nil {
				return err
			}
			_, sess, err := loadSessionState(e.meHex, key)
			if err != nil {
				return err
			}
			body := map[string]any{"v": 2, "type": "decline", "intent": key.Intent, "code": c.String("code")}
			if r := c.String("reason"); r != "" {
				body["reason"] = r
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("declined session %s, message %s\n", sessionName(key), id)
			})
			return nil
		},
	}
}

func withdrawCmd() *cli.Command {
	return &cli.Command{
		Name:      "withdraw",
		Usage:     "EXPERIMENTAL: withdraw an intent; every session of it gets the withdraw",
		ArgsUsage: "<intent event id>",
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			want := c.Args().First()
			if _, err := LookupIID(e.meHex, want); err != nil {
				return userErr(fmt.Errorf("not one of my intents: %w", err))
			}
			sessions, err := ListSessions(e.meHex)
			if err != nil {
				return err
			}
			sent := []string{}
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil || id != want {
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				_, sess, err := loadSessionState(e.meHex, key)
				if err != nil {
					return err
				}
				mid, _, err := e.send(ctx, key, sess, f.Peer, map[string]any{"v": 2, "type": "withdraw", "intent": id})
				if err != nil {
					return err
				}
				sent = append(sent, mid)
			}
			out := map[string]any{"intent": want, "sessions": len(sent), "messages": sent}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("withdrew intent %s from %d session(s)\n", want, len(sent))
			})
			return nil
		},
	}
}
