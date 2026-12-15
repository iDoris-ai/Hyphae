package intentcli

import (
	"context"
	"fmt"
	"maps"
	"strings"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func proposeCmd() *cli.Command {
	return &cli.Command{
		Name:      "propose",
		Usage:     "EXPERIMENTAL: propose full terms, or counter the current proposal with --set/--unset",
		ArgsUsage: "<session>",
		Flags: append(baseFlags(),
			&cli.StringSliceFlag{Name: "set", Usage: "term k=v (repeatable); int, comma list, or string"},
			&cli.StringSliceFlag{Name: "unset", Usage: "term keys to remove (repeatable)"},
			&cli.BoolFlag{Name: "accept", Usage: "also send my accept of this proposal"},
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
			set, err := parseSet(c.StringSlice("set"))
			if err != nil {
				return userErr(err)
			}
			unset := c.StringSlice("unset")
			curID, curTerms, _, hasCur := sess.CurrentProposal()
			var full map[string]any
			body := map[string]any{"v": 2, "type": "propose", "intent": key.Intent}
			if !hasCur {
				if len(set) == 0 {
					return userErr(fmt.Errorf("no current proposal: the first proposal needs full --set terms"))
				}
				full = set
				body["terms"] = set
			} else {
				if len(set) == 0 && len(unset) == 0 {
					return userErr(fmt.Errorf("counter must change something: --set and/or --unset"))
				}
				full = maps.Clone(curTerms)
				for k, v := range set {
					full[k] = v
				}
				for _, k := range unset {
					delete(full, k)
				}
				body["base"] = curID
				if len(set) > 0 {
					body["set"] = set
				}
				if len(unset) > 0 {
					body["unset"] = unset
				}
			}
			// Terms keys present in my record's offer must pass the projection
			// check at my current stage.
			if err := checkTermsOutgoing(rec, scenarioOf(rec), stageOf(f, e.meHex), full); err != nil {
				return userErr(err)
			}
			over, terr := intent2.CheckTerms(rec, scenarioOf(rec), full)
			if terr != nil {
				return userErr(terr)
			}
			if len(over) > 0 {
				// HUMAN GATE, step over_limit; in a non-tty this refuses.
				if _, err := humanGate(showOverLimit(over, full), nil); err != nil {
					return err
				}
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "terms": full, "relays_ok": ok}
			if c.Bool("accept") {
				aid, aok, err := e.sendAccept(ctx, key, f, sess, rec, id, full)
				if err != nil {
					return err
				}
				out["accept"] = aid
				out["accept_relays_ok"] = aok
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("proposed in session %s, message %s, terms %s\n", sessionName(key), id, mustJSON(full))
			})
			return nil
		},
	}
}

func acceptCmd() *cli.Command {
	return &cli.Command{
		Name:      "accept",
		Usage:     "EXPERIMENTAL: accept the current proposal (or the card itself); human gate when not autonomous",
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
			curID, terms, _, hasCur := sess.CurrentProposal()
			if !hasCur {
				terms = nil
			}
			over, terr := intent2.CheckTerms(rec, scenarioOf(rec), terms)
			if terr != nil {
				return userErr(terr)
			}
			ws := warningsFor(rec, f, sess, terms)
			if !intent2.AutoAllows(rec, "accept") {
				// e.g. the date scenario: accept is always a HUMAN GATE showing
				// the final confirmation; one yes covers the later confirm too
				// (01 §4.4), recorded in the session file.
				fc := buildFC(rec, f, sess, key.Intent, curID, terms)
				if _, err := humanGate(showFC(fc), fc.MustAck); err != nil {
					return err
				}
				f.PreApproved = curID
				if err := SaveSession(e.meHex, f); err != nil {
					return err
				}
			} else if len(over) > 0 || hasDangerOrBlock(ws) {
				if len(over) > 0 {
					if _, err := humanGate(showOverLimit(over, terms), nil); err != nil {
						return err
					}
				} else {
					// danger/block warnings: human gate on the final confirmation
					fc := buildFC(rec, f, sess, key.Intent, curID, terms)
					if _, err := humanGate(showFC(fc), fc.MustAck); err != nil {
						return err
					}
				}
			}
			body := map[string]any{"v": 2, "type": "accept", "intent": key.Intent}
			if hasCur {
				body["proposal"] = curID
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "relays_ok": ok}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("accepted in session %s, message %s\n", sessionName(key), id)
			})
			return nil
		},
	}
}

// sendAccept sends an accept bound to proposalID after the checks in acceptCmd
// or propose --accept ran.
func (e *env) sendAccept(ctx context.Context, key intent2.Key, f SessionFile, sess *intent2.Session, rec *intent2.Record, proposalID string, terms map[string]any) (string, []string, error) {
	over, terr := intent2.CheckTerms(rec, scenarioOf(rec), terms)
	if terr != nil {
		return "", nil, userErr(terr)
	}
	if len(over) > 0 {
		if _, err := humanGate(showOverLimit(over, terms), nil); err != nil {
			return "", nil, err
		}
	}
	body := map[string]any{"v": 2, "type": "accept", "intent": key.Intent}
	if proposalID != "" { // no proposal: accepting the card itself, so the key is left out
		body["proposal"] = proposalID
	}
	return e.send(ctx, key, sess, f.Peer, body)
}

// parseSet parses repeated k=v flags into canonical term values.
func parseSet(pairs []string) (map[string]any, error) {
	set := map[string]any{}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			return nil, fmt.Errorf("--set wants k=v, got %q", kv)
		}
		pv, err := parseValue(v)
		if err != nil {
			return nil, err
		}
		nv, err := intent2.NormValue(pv)
		if err != nil {
			return nil, fmt.Errorf("--set %s: %w", k, err)
		}
		set[k] = nv
	}
	return set, nil
}
