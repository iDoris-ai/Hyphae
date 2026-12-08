package intent2

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

var cst = time.FixedZone("CST", 8*3600)

// tradeSession: A publishes the sell intent, B responds and proposes 4200.
func tradeSession(t *testing.T) *Session {
	t.Helper()
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"category": `"trade"`, "role": `"sell"`,
		"offer": `{"item":"MacBook Air M2 16G/512G","cat":"laptop","price":450000,"cur":"cny","method":["meet"]}`,
	})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, s: s, n: 1}
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"],"pay_when":"on_meet"},"via":"agent"`), Responded)
	h.ok(pkB, proposeTerms(`{"price":420000,"cur":"cny","method":"meet","time":1797055200,`+
		`"spot":"徐家汇地铁站 9 号口","spot_kind":"metro","inspect":true,"pay_when":"on_meet"}`), Proposing)
	return s
}

func confirmInput(s *Session, terms map[string]any) ConfirmInput {
	return ConfirmInput{
		Scenario: mustScenario("trade"), Record: sellerRecord(), Session: s, MySide: 0,
		Peer: cleanPeer(), Chain: true, IntentID: intentID, ProposalID: id(9),
		Terms: terms, Now: t0, Loc: cst,
	}
}

func mustScenario(cat string) *Scenario {
	sc, ok := Lookup(cat, 1)
	if !ok {
		panic("no scenario " + cat)
	}
	return sc
}

var cleanTerms = map[string]any{"price": int64(420000), "cur": "cny", "method": "meet",
	"time": int64(1797055200), "spot": "徐家汇地铁站 9 号口", "spot_kind": "metro",
	"inspect": true, "pay_when": "on_meet"}

func TestBuildConfirmation(t *testing.T) {
	s := tradeSession(t)
	fc := BuildConfirmation(confirmInput(s, cleanTerms))

	if fc.V != 1 || fc.Step != "confirm" || fc.Intent != intentID || fc.Proposal != id(9) {
		t.Fatalf("header: %+v", fc)
	}
	if !fc.Irreversible || !slices.Equal(fc.Choices, []string{"confirm", "decline", "ask_more"}) {
		t.Fatalf("choices/irreversible: %+v", fc)
	}
	// reveals: only reveal=="confirmed" fields sendable at stage confirmed.
	if len(fc.Reveals) != 1 || fc.Reveals[0].Key != "contact" || fc.Reveals[0].Val != "微信 jason_sh" {
		t.Fatalf("reveals: %+v", fc.Reveals)
	}
	// given = my view minus my card offer: no card key may appear in given.
	card, _ := sellerRecord().Card()
	for k := range card {
		if _, ok := fc.Given[k]; ok {
			t.Fatalf("given contains card key %q: %+v", k, fc.Given)
		}
	}
	// got = peer view.
	if fc.Got["pay_when"] != "on_meet" {
		t.Fatalf("got: %+v", fc.Got)
	}
	// action renders time in Loc and price in yuan.
	if !strings.Contains(fc.Action, "12月12日 14:00") || !strings.Contains(fc.Action, "4200 元") ||
		!strings.Contains(fc.Action, "MacBook Air M2 16G/512G") || !strings.Contains(fc.Action, "当面验货后付款") {
		t.Fatalf("action: %q", fc.Action)
	}
	// clean trade: only stranger warning, no must_ack.
	if !slices.Equal(warnCodes(fc.Warnings), []string{"stranger"}) || len(fc.MustAck) != 0 {
		t.Fatalf("warnings/must_ack: %v %v", warnCodes(fc.Warnings), fc.MustAck)
	}
	// expires_at = min(record expires, now+48h); record expires at t0+30d so now+48h wins.
	if fc.ExpiresAt != t0+48*3600 {
		t.Fatalf("expires_at: %d", fc.ExpiresAt)
	}
	if fc.Peer.Key != pkB || fc.Peer.Score.N != 9 || fc.Peer.Score.Avg != 46 || !fc.Peer.Chain {
		t.Fatalf("peer: %+v", fc.Peer)
	}
	if len(fc.Effects) == 0 || len(fc.Outside) != 2 {
		t.Fatalf("effects/outside: %v %v", fc.Effects, fc.Outside)
	}

	// JSON shape per §4.4.
	b, err := json.Marshal(fc)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"v", "step", "intent", "proposal", "action", "terms", "irreversible",
		"reveals", "effects", "outside", "given", "got", "peer", "warnings", "must_ack", "choices", "expires_at"} {
		if _, ok := raw[k]; !ok {
			t.Fatalf("json missing %q: %s", k, b)
		}
	}
	peer := raw["peer"].(map[string]any)
	for _, k := range []string{"key", "name", "relation", "chain", "score", "attests", "first_seen_at"} {
		if _, ok := peer[k]; !ok {
			t.Fatalf("peer json missing %q", k)
		}
	}
}

func TestBuildConfirmationDangerMustAck(t *testing.T) {
	s := tradeSession(t)
	terms := map[string]any{"price": int64(420000), "method": "ship", "spot_kind": "home"}
	fc := BuildConfirmation(confirmInput(s, terms))
	if !slices.Equal(fc.MustAck, []string{"private_place", "ship_risk"}) {
		t.Fatalf("must_ack: %v", fc.MustAck) // sorted by sev desc then code: both danger, code asc
	}
}

func TestCheckAnswer(t *testing.T) {
	s := tradeSession(t)
	fc := BuildConfirmation(confirmInput(s, cleanTerms))
	ok := Answer{Choice: "confirm", Proposal: id(9)}

	if err := CheckAnswer(fc, ok, id(9), t0); err != nil {
		t.Fatalf("clean answer must pass: %v", err)
	}
	// stale proposal: a counter arrived after the confirmation was shown.
	if err := CheckAnswer(fc, ok, id(10), t0); !errors.Is(err, ErrStaleProposal) {
		t.Fatalf("stale: %v", err)
	}
	// answer naming a different proposal than shown.
	if err := CheckAnswer(fc, Answer{Choice: "confirm", Proposal: id(10)}, id(9), t0); !errors.Is(err, ErrStaleProposal) {
		t.Fatalf("mismatched answer proposal: %v", err)
	}
	// expired.
	if err := CheckAnswer(fc, ok, id(9), fc.ExpiresAt+1); !errors.Is(err, ErrConfirmExpired) {
		t.Fatalf("expiry: %v", err)
	}

	// danger warnings must be acked.
	terms := map[string]any{"price": int64(420000), "method": "ship"}
	fc = BuildConfirmation(confirmInput(s, terms))
	if !slices.Equal(fc.MustAck, []string{"ship_risk"}) {
		t.Fatalf("must_ack: %v", fc.MustAck)
	}
	if err := CheckAnswer(fc, Answer{Choice: "confirm", Proposal: id(9)}, id(9), t0); !errors.Is(err, ErrMissingAck) {
		t.Fatalf("missing ack: %v", err)
	}
	if err := CheckAnswer(fc, Answer{Choice: "confirm", Proposal: id(9), Ack: []string{"ship_risk"}}, id(9), t0); err != nil {
		t.Fatalf("full ack must pass: %v", err)
	}

	// block warning always fails.
	fc.Warnings = append(fc.Warnings, Warning{Code: "minor_suspect", Sev: "block", By: "rule", Msg: "x"})
	if err := CheckAnswer(fc, Answer{Choice: "confirm", Proposal: id(9), Ack: []string{"ship_risk"}}, id(9), t0); !errors.Is(err, ErrBlocked) {
		t.Fatalf("block: %v", err)
	}
}

func TestBuildConfirmationDate(t *testing.T) {
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"category": `"date"`,
		"offer":    `{"seek":"partner","interests":["徒步","看展"]}`,
	})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, s: s, n: 1}
	h.ok(pkB, ref("respond", `,"fields":{"gender":"f","age_band":"25_29"},"via":"agent"`), Responded)

	peer := cleanPeer()
	peer.Adult = false
	peer.ScoreN = 0
	fc := BuildConfirmation(ConfirmInput{
		Scenario: mustScenario("date"), Record: dateRecord(), Session: s, MySide: 0,
		Peer: peer, Chain: true, IntentID: intentID, Terms: map[string]any{}, Now: t0, Loc: cst,
	})
	if fc.Proposal != "" {
		t.Fatalf("date has no proposal: %q", fc.Proposal)
	}
	if !strings.Contains(fc.Action, "互加为 Hyphae 好友") {
		t.Fatalf("date action: %q", fc.Action)
	}
	// date's fixed safety lines are in outside.
	if len(fc.Outside) != 3 || !strings.Contains(fc.Outside[2], "公共场所") {
		t.Fatalf("date outside: %v", fc.Outside)
	}
	codes := warnCodes(fc.Warnings)
	if !slices.Contains(codes, "age_unverified") || !slices.Contains(codes, "no_history") {
		t.Fatalf("date warnings: %v", codes)
	}
}
