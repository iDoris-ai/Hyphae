package intentcli

import (
	"context"
	"errors"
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
			key, f, err := sessionRef(e.sk, c.Args().First())
			if err != nil {
				return err
			}
			rec, err := recordOf(e.sk, f)
			if err != nil {
				return err
			}
			f, sess, err := loadSessionState(e.sk, key)
			if err != nil {
				return err
			}
			if st := sess.StateAt(nowFn()); st != intent2.Matched {
				return userErr(fmt.Errorf("confirm is only valid in Matched, session is %s", stateName(st)))
			}
			matchedProp := sess.MatchedProposal()
			fc := buildFC(rec, f, sess, key.Intent, matchedProp, termsOf(f, sess, scenarioOf(rec)))
			if len(fc.Choices) == 0 {
				return userErr(errors.New("nothing to confirm: already confirmed, or the session is over"))
			}
			// HUMAN GATE (decision 6): show the final confirmation, require
			// `yes` plus one line per must_ack danger code.
			acks, err := humanGate(showFC(fc), fc.MustAck)
			if err != nil {
				return err
			}
			// CheckAnswer against the CURRENT session right before signing: a
			// sync may have applied a decline or the peer's confirm meanwhile.
			if sess, err = reloadAfterGate(e.sk, key, sess, len(f.Log)); err != nil {
				return err
			}
			if st := sess.StateAt(nowFn()); st != intent2.Matched || sess.MatchedProposal() != matchedProp {
				return userErr(fmt.Errorf("session is now %s; nothing was sent", stateName(st)))
			}
			curID, _, _, _ := sess.CurrentProposal()
			ans := intent2.Answer{Choice: "confirm", Proposal: fc.Proposal, Ack: acks}
			cur := confirmInput(rec, f, sess, key.Intent, curID, termsOf(f, sess, scenarioOf(rec)))
			if err := intent2.CheckAnswer(fc, ans, cur); err != nil {
				return userErr(err)
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, confirmBody(key.Intent, curID))
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok, "proposal": curID}
			// If the peer has already confirmed, send my reveal immediately,
			// then make the peer a friend (a local effect). The confirm is out
			// either way, so a failure here is reported, not returned; the
			// next sync retries both.
			if sess.Confirmed(1 - f.Side) {
				if rid, rok, rerr := e.maybeReveal(ctx, key, &f, sess, rec); rerr != nil {
					out["reveal_error"] = rerr.Error()
				} else if rid != "" {
					out["reveal"] = rid
					out["reveal_relays_ok"] = rok
				}
				if err := befriend(e.meHex, f.Peer); err != nil {
					out["befriend_error"] = err.Error()
				}
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("confirmed session %s, message %s\n", sessionName(key), id)
				if rid, _ := out["reveal"]; rid != nil {
					fmt.Printf("peer already confirmed; reveal sent: %s\n", rid)
				}
				for _, k := range []string{"reveal_error", "befriend_error"} {
					if msg, ok := out[k]; ok {
						fmt.Printf("%s: %s (run `hyphae intent sync` to retry)\n", k, cleanText(fmt.Sprint(msg)))
					}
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
