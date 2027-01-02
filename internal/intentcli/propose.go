package intentcli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"time"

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
			sc := scenarioOf(rec)
			if n := len(mineApplied(f, e.meHex, "propose")); n >= rec.Mandate.Proposals {
				return userErr(fmt.Errorf("mandate.proposals allows %d proposal(s), %d made", rec.Mandate.Proposals, n))
			}
			set, err := parseSet(sc, c.StringSlice("set"))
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
			// What I put into the terms must come from my record at my current
			// stage; terms carried over from the peer's proposal are theirs.
			if err := checkTermsOutgoing(rec, sc, stageOf(f, e.meHex), set); err != nil {
				return userErr(err)
			}
			over, terr := intent2.CheckTerms(rec, sc, full)
			if terr != nil {
				return userErr(terr)
			}
			why, danger := "", []string{}
			if !intent2.AutoAllows(rec, "propose", peerInfo(e.meHex, f).Relation) {
				why = "mandate.auto 不包括 propose：这份提案需要人亲自批准。"
			}
			for _, w := range warningsFor(rec, f, sess, full) {
				switch w.Sev {
				case "block":
					return userErr(fmt.Errorf("block warning %s: this session can only be declined", w.Code))
				case "danger":
					danger = append(danger, w.Code)
					why += fmt.Sprintf(" 危险警示 %s: %s", w.Code, w.Msg)
				}
			}
			// HUMAN GATE before anything is sent: with --accept it is the accept
			// gate (which also shows over_limit), else the over_limit gate.
			var consent json.RawMessage
			if c.Bool("accept") {
				if consent, err = e.acceptGate(rec, f, sess, key.Intent, "", full, over, why); err != nil {
					return err
				}
			} else if len(over) > 0 || why != "" {
				if _, err := humanGate(showOverLimit(over, full, why), danger); err != nil {
					return err
				}
			}
			if sess, err = reloadAfterGate(e.sk, key, sess, f.Log); err != nil {
				return err
			}
			id, ok, err := e.send(ctx, key, sess, f.Peer, body)
			if loggedNotSent(err) && c.Bool("accept") {
				return fmt.Errorf("%w; its accept was not signed: once sync has sent the proposal, run `hyphae intent accept`", err)
			} else if err != nil {
				return err
			}
			out := map[string]any{"session": sessionName(key), "message": id, "terms": full, "relays_ok": ok}
			if c.Bool("accept") {
				aid, aok, err := e.send(ctx, key, sess, f.Peer, map[string]any{"v": 2, "type": "accept", "intent": key.Intent, "proposal": id})
				if err != nil && !loggedNotSent(err) {
					return fmt.Errorf("proposal %s was sent, but its accept failed (%w); run `hyphae intent accept` for it", id, err)
				} else if err != nil {
					return fmt.Errorf("proposal %s was sent; its accept: %w", id, err)
				}
				out["accept"] = aid
				out["accept_relays_ok"] = aok
				e.saveConsentAfterSend(key, consent, out)
			}
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("proposed in session %s, message %s, terms %s\n", sessionName(key), id, mustJSON(full))
				if w, ok := out["warning"]; ok {
					fmt.Println("warning:", w)
				}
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
			curID, _, _, hasCur := sess.CurrentProposal()
			terms := termsOf(f, sess, scenarioOf(rec))
			over, terr := intent2.CheckTerms(rec, scenarioOf(rec), terms)
			if terr != nil {
				return userErr(terr)
			}
			consent, err := e.acceptGate(rec, f, sess, key.Intent, curID, terms, over, "")
			if err != nil {
				return err
			}
			if sess, err = reloadAfterGate(e.sk, key, sess, f.Log); err != nil {
				return err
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
			e.saveConsentAfterSend(key, consent, out)
			common.Emit(e.jsonMode, out, func() {
				fmt.Printf("accepted in session %s, message %s\n", sessionName(key), id)
				if w, ok := out["warning"]; ok {
					fmt.Println("warning:", w)
				}
			})
			return nil
		},
	}
}

// acceptGate runs every check an accept needs (01 §3.6, §4.2; 02 §1). It
// refuses when a must-disclose field is missing, the peer fails one of my
// needs, or a block warning exists. It asks the person (final confirmation
// plus any over_limit keys) when mandate.auto does not cover accept, a danger
// warning or an unknown need exists, terms are over limits, or why is set.
// After a yes it returns the consent snapshot of what was shown; the caller
// saves it only once the accept is sent (saveConsentAfterSend), so a refused
// or failed send leaves no consent behind. Nil means no person was asked.
func (e *env) acceptGate(rec *intent2.Record, f SessionFile, sess *intent2.Session, intentID, propID string, terms map[string]any, over []string, why string) (json.RawMessage, error) {
	sc := scenarioOf(rec)
	if miss := missingDisclosure(sc, rec, f, sess); len(miss) > 0 {
		return nil, userErr(fmt.Errorf("must be disclosed before any accept: %v", miss))
	}
	m := matchOf(rec, f, sess, e.meHex)
	if len(m.Fail) > 0 {
		return nil, userErr(fmt.Errorf("the peer fails my need %v: decline with code no_fit instead", m.Fail))
	}
	// The confirmation is about these terms: with --accept they are a counter
	// that is not the session's current proposal yet, so terms, action and
	// warnings (hence must_ack) are rebuilt from them, never from the old one.
	fc := buildFC(rec, f, sess, intentID, propID, terms)
	alt := intent2.BuildConfirmation(intent2.ConfirmInput{Scenario: sc, Record: rec, Peer: peerInfo(e.meHex, f),
		IntentID: intentID, ProposalID: propID, Terms: terms, Now: nowFn(), Loc: time.Local})
	fc.Proposal, fc.Terms, fc.Action = propID, alt.Terms, alt.Action
	fc.Warnings, fc.MustAck = warningsFor(rec, f, sess, terms), []string{}
	for _, w := range fc.Warnings {
		if w.Sev == "danger" {
			fc.MustAck = append(fc.MustAck, w.Code)
		}
	}
	for _, w := range fc.Warnings {
		if w.Sev == "block" {
			return nil, userErr(fmt.Errorf("block warning %s: this session can only be declined", w.Code))
		}
	}
	human := !intent2.AutoAllows(rec, "accept", peerInfo(e.meHex, f).Relation) || len(fc.MustAck) > 0 || len(m.Unknown) > 0
	if !human && len(over) == 0 && why == "" {
		return nil, nil
	}
	show := showFC(fc)
	if len(over) > 0 || why != "" {
		show = func() { showFC(fc)(); showOverLimit(over, terms, why)() }
	}
	if _, err := humanGate(show, fc.MustAck); err != nil {
		return nil, err
	}
	// What the person just approved; a later pre-approved confirm needs it unchanged.
	return consentSnapshot(rec, f, sess, terms), nil
}

// saveConsentAfterSend stores the consent of a gated accept that was sent. A
// failure only warns: the accept is out, and the confirm then asks again.
func (e *env) saveConsentAfterSend(key intent2.Key, consent json.RawMessage, out map[string]any) {
	if consent == nil {
		return
	}
	if err := SaveConsent(e.sk, key, consent); err != nil {
		out["warning"] = fmt.Sprintf("accept sent; the confirm will need a manual yes (consent not saved: %v)", err)
	}
}

// missingDisclosure lists must-disclose fields not given yet (02 §1):
// MustDisclose is keyed by role, so in trade only the seller's side must
// have given cond and defects, and in a symmetric scenario ("") both sides.
func missingDisclosure(sc *intent2.Scenario, rec *intent2.Record, f SessionFile, sess *intent2.Session) []string {
	var miss []string
	for side := range 2 {
		role := rec.Role
		if side != f.Side && len(sc.Roles) == 2 {
			role = sc.Roles[0]
			if rec.Role == sc.Roles[0] {
				role = sc.Roles[1]
			}
		}
		view := sess.View(side)
		for _, k := range sc.MustDisclose[role] {
			if _, ok := view[k]; !ok {
				miss = append(miss, fmt.Sprintf("side %d %s", side, k))
			}
		}
	}
	return miss
}

// parseSet parses repeated k=v flags into canonical term values. The flag
// splits its value on commas, so a piece without "=" is glued back onto the
// previous pair: a list (cuisine=hotpot,bbq) or a text with a comma.
func parseSet(sc *intent2.Scenario, pieces []string) (map[string]any, error) {
	var pairs []string
	for _, p := range pieces {
		if len(pairs) > 0 && !strings.Contains(p, "=") {
			pairs[len(pairs)-1] += "," + p
		} else {
			pairs = append(pairs, strings.TrimLeft(p, " "))
		}
	}
	set := map[string]any{}
	for _, kv := range pairs {
		k, v, ok := strings.Cut(kv, "=")
		if k = strings.TrimSpace(k); !ok || k == "" {
			return nil, fmt.Errorf("--set wants k=v, got %q", kv)
		}
		nv, err := intent2.NormValue(parseValue(v, sc.Fields[k].Type == intent2.TText))
		if err != nil {
			return nil, fmt.Errorf("--set %s: %w", k, err)
		}
		set[k] = nv
	}
	return set, nil
}
