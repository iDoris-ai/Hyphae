package intentcli

import (
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func confirmCmd() *cli.Command {
	return &cli.Command{
		Name:      "confirm",
		Usage:     "EXPERIMENTAL: only in Matched — human gate on the final confirmation, then send confirm",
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
			if sess.StateAt(now) != intent2.Matched {
				return userErr(fmt.Errorf("confirm is only valid in Matched, session is %s", stateName(sess.StateAt(now))))
			}
			matchedProp := sess.MatchedProposal()
			_, terms, _, _ := sess.CurrentProposal()
			fc := buildFC(rec, f, sess, key.Intent, matchedProp, terms)
			// HUMAN GATE (decision 6): show the final confirmation, require
			// `yes` plus one line per must_ack danger code.
			acks, err := humanGate(showFC(fc), fc.MustAck)
			if err != nil {
				return err
			}
			// CheckAnswer against the CURRENT proposal right before signing.
			curID, _, _, _ := sess.CurrentProposal()
			ans := intent2.Answer{Choice: "confirm", Proposal: fc.Proposal, Ack: acks}
			if err := intent2.CheckAnswer(fc, ans, curID, nowFn()); err != nil {
				return userErr(err)
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer,
				confirmBody(key.Intent, curID))
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok, "proposal": curID}
			// If the peer has already confirmed, send my reveal immediately.
			if sess.Confirmed(1 - f.Side) {
				if err := befriend(e.meHex, f.Peer); err != nil {
					return err
				}
				if rid, rok, rerr := e.maybeReveal(ctx, key, &f, sess, rec); rerr != nil {
					return rerr
				} else if rid != "" {
					out["reveal"] = rid
					out["reveal_relays_ok"] = rok
				}
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("confirmed session %s, message %s\n", sessionName(key), id)
				if rid, _ := out["reveal"]; rid != nil {
					fmt.Printf("peer already confirmed; reveal sent: %s\n", rid)
				}
			})
			return nil
		},
	}
}

// confirmBody leaves the proposal key out when the match had no proposal.
func confirmBody(intentID, proposalID string) map[string]any {
	body := map[string]any{"v": 2, "type": "confirm", "intent": intentID}
	if proposalID != "" {
		body["proposal"] = proposalID
	}
	return body
}
