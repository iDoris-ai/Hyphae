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
			now := nowFn()
			state := sess.StateAt(now)
			pid, terms, by, hasProp := sess.CurrentProposal()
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
				"reveal_sent":  f.RevealedSent,
				"pre_approved": f.PreApproved,
			}
			if state == intent2.Confirmed {
				out["revealed"] = sess.Revealed(1 - f.Side)
			}
			if state == intent2.Matched {
				fc := buildFC(rec, f, sess, key.Intent, sess.MatchedProposal(), terms)
				out["final_confirmation"] = fc
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("session %s  state=%s side=%d peer=%s\n", sessionName(key), stateName(state), f.Side, npubOf(f.Peer))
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
