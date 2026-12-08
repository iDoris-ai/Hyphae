package intentcli

import (
	"context"
	"fmt"
	"time"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// peerInfo is the trial-version peer summary: relation and first-seen only
// (03: no chain/score lookups in the trial).
func peerInfo(f SessionFile) intent2.PeerInfo {
	return intent2.PeerInfo{Key: f.Peer, Relation: "stranger", FirstSeenAt: f.IntentObservedAt}
}

func warningsFor(rec *intent2.Record, f SessionFile, sess *intent2.Session, terms map[string]any) []intent2.Warning {
	return intent2.Warnings(intent2.WarnInput{Scenario: scenarioOf(rec), Record: rec, Role: rec.Role,
		Session: sess, MySide: f.Side, Peer: peerInfo(f), Terms: terms, Now: nowFn(), Loc: time.Local})
}

func hasDangerOrBlock(ws []intent2.Warning) bool {
	for _, w := range ws {
		if w.Sev == "danger" || w.Sev == "block" {
			return true
		}
	}
	return false
}

// matchMap renders a MatchResult with stable JSON field names.
func matchMap(m intent2.MatchResult) map[string]any {
	orEmpty := func(s []string) []string {
		if s == nil {
			return []string{}
		}
		return s
	}
	return map[string]any{"fail": orEmpty(m.Fail), "unknown": orEmpty(m.Unknown), "ask": orEmpty(m.Ask),
		"unknown_sensitive": orEmpty(m.UnknownSensitive), "undecided": orEmpty(m.Undecided), "score": m.Score}
}

func matchOf(rec *intent2.Record, f SessionFile, sess *intent2.Session, meHex string) intent2.MatchResult {
	return intent2.Match(rec, scenarioOf(rec), sess.View(1-f.Side), myRound(f, meHex) < intent2.MaxRound)
}

// buildFC builds the final confirmation for a session's matched proposal.
func buildFC(rec *intent2.Record, f SessionFile, sess *intent2.Session, intentID, proposalID string, terms map[string]any) intent2.FinalConfirmation {
	return intent2.BuildConfirmation(intent2.ConfirmInput{Scenario: scenarioOf(rec), Record: rec,
		Session: sess, MySide: f.Side, Peer: peerInfo(f), Chain: true,
		IntentID: intentID, ProposalID: proposalID, Terms: terms, Now: nowFn(), Loc: time.Local})
}

// confirmedRevealFields are the record's reveal=confirmed fields that may go
// out after both sides confirmed (inferred never leaves the device).
func confirmedRevealFields(rec *intent2.Record) map[string]any {
	out := map[string]any{}
	for k, fd := range rec.Offer {
		if fd.Tier == "match_only" && fd.Reveal == "confirmed" && fd.Src != "inferred" {
			out[k] = fd.Val
		}
	}
	return out
}

// maybeReveal sends my one reveal if the session is Confirmed, I have
// reveal=confirmed fields and I have not sent it yet; then marks it sent.
func (e *env) maybeReveal(ctx context.Context, key intent2.Key, f *SessionFile, sess *intent2.Session, rec *intent2.Record) (string, []string, error) {
	if f.RevealedSent {
		return "", nil, nil
	}
	fields := confirmedRevealFields(rec)
	if len(fields) == 0 {
		return "", nil, nil
	}
	if err := rec.CheckOutgoing("confirmed", fields); err != nil {
		return "", nil, err
	}
	id, ok, err := e.send(ctx, key, sess, f.Peer, map[string]any{"v": 2, "type": "reveal", "intent": key.Intent, "fields": fields})
	if err != nil {
		return "", nil, err
	}
	f.RevealedSent = true
	if err := SaveSession(e.meHex, *f); err != nil {
		return "", nil, err
	}
	return id, ok, nil
}

// showFC renders a final confirmation for the human gate: action, terms,
// reveals, given/got, peer, warnings, effects and outside are all shown in
// full (01 §4.4: never foldable into one button).
func showFC(fc intent2.FinalConfirmation) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 最终确认 (final confirmation) ===")
		fmt.Fprintf(gateOut, "步骤 step: %s\n", fc.Step)
		fmt.Fprintf(gateOut, "将发生 action: %s\n", fc.Action)
		fmt.Fprintf(gateOut, "条款 terms: %s\n", mustJSON(fc.Terms))
		fmt.Fprintf(gateOut, "将交给对方 reveals: %s\n", mustJSON(fc.Reveals))
		fmt.Fprintf(gateOut, "你已说过 given: %s\n", mustJSON(fc.Given))
		fmt.Fprintf(gateOut, "对方说过 got: %s\n", mustJSON(fc.Got))
		fmt.Fprintf(gateOut, "对方 peer: %s\n", mustJSON(fc.Peer))
		fmt.Fprintf(gateOut, "警示 warnings: %s\n", mustJSON(fc.Warnings))
		if len(fc.MustAck) > 0 {
			fmt.Fprintf(gateOut, "必须逐条确认 must_ack: %v\n", fc.MustAck)
		}
		fmt.Fprintf(gateOut, "本机副作用 effects: %s\n", mustJSON(fc.Effects))
		fmt.Fprintf(gateOut, "协议之外 outside: %s\n", mustJSON(fc.Outside))
		fmt.Fprintf(gateOut, "过期 expires_at: %d\n", fc.ExpiresAt)
	}
}
