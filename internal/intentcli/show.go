package intentcli

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func showCmd() *cli.Command {
	return &cli.Command{
		Name:      "show",
		Usage:     "EXPERIMENTAL: show one session — state, views, proposal, match, warnings, final confirmation",
		ArgsUsage: "<session>",
		Flags:     baseFlags(),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			key, f, err := sessionRef(e.sk, c.Args().First())
			if err != nil {
				return err
			}
			rec, err := recordOf(e.sk, f)
			if err != nil {
				return err
			}
			_, sess, err := loadSessionState(e.sk, key)
			if err != nil {
				return err
			}
			now := nowFn()
			state := sess.StateAt(now)
			pid, _, by, hasProp := sess.CurrentProposal()
			terms := termsOf(f, sess, scenarioOf(rec))
			var prop map[string]any
			if hasProp {
				prop = map[string]any{"id": pid, "by_side": by, "terms": terms}
			}
			out := map[string]any{
				"session": sessionName(key), "state": stateName(state), "side": f.Side, "peer": npubOf(f.Peer),
				"my_view":      sess.View(f.Side),
				"peer_view":    sess.View(1 - f.Side),
				"changed":      sess.Changed(1 - f.Side),
				"proposal":     prop,
				"match":        matchMap(matchOf(rec, f, sess, e.meHex)),
				"warnings":     warningsFor(rec, f, sess, terms),
				"reveal_sent":  f.RevealedSent || sess.Revealed(f.Side) != nil,
				"pre_approved": preApproved(rec, f, sess) && autoConfirmBlock(rec, f, sess) == "",
			}
			if state == intent2.Confirmed {
				out["revealed"] = sess.Revealed(1 - f.Side)
			}
			// Matched or Confirmed, or before a human-only accept (the date scenario shows the
			// final confirmation before accept, 01 §4.4).
			engaged := state == intent2.Responded || state == intent2.Disclosing || state == intent2.Proposing
			if state == intent2.Matched || state == intent2.Confirmed || engaged && !intent2.AutoAllows(rec, "accept", peerInfo(e.meHex, f).Relation) {
				out["final_confirmation"] = buildFC(rec, f, sess, key.Intent, pid, terms)
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("session %s  state=%s side=%d peer=%s reveal_sent=%v pre_approved=%v\n", sessionName(key),
					stateName(state), f.Side, npubOf(f.Peer), out["reveal_sent"], out["pre_approved"])
				fmt.Printf("my view: %s\npeer view: %s\n", mustJSON(sess.View(f.Side)), mustJSON(sess.View(1-f.Side)))
				if hasProp {
					fmt.Printf("proposal %s (by side %d): %s\n", pid, by, mustJSON(terms))
				}
				fmt.Printf("match: %s\nwarnings: %s\n", mustJSON(out["match"]), mustJSON(out["warnings"]))
				if fc, ok := out["final_confirmation"]; ok {
					fmt.Printf("final_confirmation: %s\n", mustJSON(fc))
				}
				if rev, ok := out["revealed"]; ok {
					fmt.Printf("revealed by peer: %s\n", mustJSON(rev))
				}
			})
			return nil
		},
	}
}
