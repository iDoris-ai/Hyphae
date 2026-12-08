package intentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func syncCmd() *cli.Command {
	return &cli.Command{
		Name:  "sync",
		Usage: "EXPERIMENTAL: fetch session messages, apply them, print per-session state; send pending reveals and pre-approved confirms",
		Flags: append(baseFlags(),
			&cli.Int64Flag{Name: "since", Usage: "Only fetch messages created after this Unix time", Value: 0},
			&cli.IntFlag{Name: "limit", Usage: "Most messages to fetch", Value: 100},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			now := nowFn()
			filter := MessageFilter(e.meHex, nostr.Timestamp(c.Int64("since")), c.Int("limit"))
			events, failed := fetchFn(ctx, e.relays, filter, time.Duration(c.Int("timeout"))*time.Second)
			touched := map[intent2.Key][]string{} // newly appended message types per session
			for i := range events {
				ev := &events[i]
				opened, err := OpenMessage(ev, e.skHex)
				if err != nil {
					continue
				}
				msg, err := intent2.Parse(opened)
				if err != nil {
					continue
				}
				key, err := e.route(msg, opened)
				if err != nil {
					continue
				}
				before := logLen(e.meHex, key)
				if err := AppendEvent(e.meHex, key, *ev, opened.Content, now); err != nil {
					continue
				}
				if after := logLen(e.meHex, key); after > before {
					f, _ := LoadSession(e.meHex, key)
					for _, ent := range f.Log[before:] {
						var h struct {
							Type string `json:"type"`
						}
						if json.Unmarshal(ent.Plain, &h) == nil {
							touched[key] = append(touched[key], h.Type)
						}
					}
				}
			}
			reports := []map[string]any{}
			for key, newTypes := range touched {
				f, sess, err := loadSessionState(e.meHex, key)
				if err != nil {
					return err
				}
				reports = append(reports, sessionReport(e, key, f, sess, newTypes))
			}
			// Sweeps over every session: pending reveal after Confirmed, and a
			// pre-approved confirm once Matched (01 §4.4).
			revealed := []string{}
			confirmed := []string{}
			sessions, err := ListSessions(e.meHex)
			if err != nil {
				return err
			}
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil {
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				_, sess, err := loadSessionState(e.meHex, key)
				if err != nil {
					return err
				}
				rec, err := recordOf(e.meHex, f)
				if err != nil {
					return err
				}
				switch sess.StateAt(now) {
				case intent2.Confirmed:
					if err := befriend(e.meHex, f.Peer); err != nil {
						return err
					}
					if rid, _, err := e.maybeReveal(ctx, key, &f, sess, rec); err != nil {
						return err
					} else if rid != "" {
						revealed = append(revealed, sessionName(key))
					}
				case intent2.Matched:
					if f.PreApproved != "" && f.PreApproved == sess.MatchedProposal() && !sess.Confirmed(f.Side) {
						mid, _, err := e.send(ctx, key, sess, f.Peer,
							map[string]any{"v": 2, "type": "confirm", "intent": id, "proposal": sess.MatchedProposal()})
						if err != nil {
							return err
						}
						confirmed = append(confirmed, sessionName(key)+" "+mid)
					}
				}
			}
			out := map[string]any{"sessions": reports, "revealed": revealed, "confirmed": confirmed, "failed_relays": failed}
			common.Emit(e.jsonMode, out, func() {
				for _, r := range reports {
					fmt.Printf("session %s: state=%s new=%v\n", r["session"], r["state"], r["new"])
				}
				for _, s := range revealed {
					fmt.Printf("reveal sent in %s\n", s)
				}
				for _, s := range confirmed {
					fmt.Printf("pre-approved confirm sent in %s\n", s)
				}
			})
			return nil
		},
	}
}

func logLen(me string, key intent2.Key) int {
	f, err := LoadSession(me, key)
	if err != nil {
		return 0
	}
	return len(f.Log)
}

// sessionReport renders one session for sync output: state, new message types,
// deterministic match, warnings, current proposal and its CheckTerms over.
func sessionReport(e *env, key intent2.Key, f SessionFile, sess *intent2.Session, newTypes []string) map[string]any {
	rec, err := recordOf(e.meHex, f)
	if err != nil {
		return map[string]any{"session": sessionName(key), "error": err.Error()}
	}
	pid, terms, by, hasProp := sess.CurrentProposal()
	var prop map[string]any
	over := []string{}
	if hasProp {
		prop = map[string]any{"id": pid, "by_side": by, "terms": terms}
		over, _ = intent2.CheckTerms(rec, scenarioOf(rec), terms)
	}
	return map[string]any{
		"session": sessionName(key), "state": stateName(sess.StateAt(nowFn())), "new": newTypes,
		"match":    matchMap(matchOf(rec, f, sess, e.meHex)),
		"warnings": warningsFor(rec, f, sess, terms),
		"proposal": prop, "terms_over": over,
	}
}
