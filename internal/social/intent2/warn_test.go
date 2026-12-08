package intent2

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func warnCodes(ws []Warning) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Code
	}
	return out
}

func cleanPeer() PeerInfo {
	return PeerInfo{Key: pkB, Name: "小林", Relation: "stranger",
		Chain: true, FirstSeenAt: t0 - 30*24*3600, ScoreAvg: 46, ScoreN: 9, Adult: true}
}

func TestWarningsCleanTrade(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	// Prepay-free trade example: only the stranger warning fires.
	ws := Warnings(WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell",
		MySide: 0, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"price": int64(420000), "method": "meet", "spot_kind": "metro"}})
	if !slices.Equal(warnCodes(ws), []string{"stranger"}) {
		t.Fatalf("clean trade warnings: %+v", ws)
	}
	for _, w := range ws {
		if w.By != "rule" || w.Msg == "" {
			t.Fatalf("warning must be rule-based with a fixed msg: %+v", w)
		}
	}
}

func TestWarningsTrade(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	base := WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell",
		MySide: 0, Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet", "price": int64(420000)}}

	in := base
	in.Terms = map[string]any{"method": "ship"}
	ws := Warnings(in)
	if !slices.Equal(warnCodes(ws), []string{"ship_risk", "stranger"}) {
		t.Fatalf("ship: %v", warnCodes(ws)) // danger sorts before info
	}
	if ws[0].Sev != "danger" {
		t.Fatalf("ship_risk must be danger: %+v", ws[0])
	}

	in = base
	in.Terms = map[string]any{"method": "meet", "spot_kind": "home"}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "private_place") {
		t.Fatalf("home spot: %v", codes)
	}

	in = base
	in.Terms = map[string]any{"method": "meet", "price": int64(500000)}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "high_value") {
		t.Fatalf("5000 yuan: %v", codes)
	}

	// price_too_low: buyer only, peer card price < half of my price.max.
	h := newHarness(t)
	h.ok(pkB, ref("respond", `,"fields":{"price":200000,"inspect":false},"via":"agent"`), Responded)
	in = WarnInput{Scenario: trade, Record: buyerRecord(), Role: "buy", Session: h.s,
		MySide: 0, Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet"}}
	codes := warnCodes(Warnings(in))
	if !slices.Contains(codes, "price_too_low") || !slices.Contains(codes, "no_inspect") {
		t.Fatalf("buyer vs cheap no-inspect peer: %v", codes)
	}
}

func TestWarningsIdentityAndText(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	peer := cleanPeer()
	peer.FirstSeenAt = t0 - 3600 // first seen an hour ago
	peer.ScoreN = 0
	ws := Warnings(WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell",
		MySide: 0, Peer: peer, Now: t0, Terms: map[string]any{"method": "meet"}})
	if codes := warnCodes(ws); !slices.Contains(codes, "new_identity") {
		t.Fatalf("new identity: %v", codes)
	}

	// link_in_text: quote is sanitized (control chars stripped, <=120 runes).
	ws = Warnings(WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell",
		MySide: 0, Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet"},
		PeerText: map[string]string{id(7): "加我 https://evil.example/\x00\x07" + strings.Repeat("字", 200)}})
	var link *Warning
	for i := range ws {
		if ws[i].Code == "link_in_text" {
			link = &ws[i]
		}
	}
	if link == nil {
		t.Fatalf("link_in_text missing: %v", warnCodes(ws))
	}
	if link.Ev == nil || link.Ev.Event != id(7) || !strings.Contains(link.Ev.Quote, "https://") {
		t.Fatalf("bad evidence: %+v", link.Ev)
	}
	if strings.ContainsAny(link.Ev.Quote, "\x00\x07") || len([]rune(link.Ev.Quote)) > 120 {
		t.Fatalf("quote not sanitized: %q", link.Ev.Quote)
	}

	// changed_claim comes from the other side's changed disclosures.
	h := newHarness(t)
	h.ok(pkB, ref("respond", `,"fields":{"k":"v"},"via":"agent"`), Responded)
	h.ok(pkB, disclose(1, `"k":"w"`), Disclosing)
	ws = Warnings(WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell", Session: h.s,
		MySide: 0, Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet"}})
	found := false
	for _, w := range ws {
		if w.Code == "changed_claim" && w.Ev != nil && w.Ev.Key == "k" {
			found = true
		}
	}
	if !found {
		t.Fatalf("changed_claim missing: %+v", ws)
	}
}

func TestWarningsMealAndDate(t *testing.T) {
	meal, _ := Lookup("meal", 1)
	date, _ := Lookup("date", 1)
	loc := time.FixedZone("CST", 8*3600)
	late := time.Date(2026, 12, 12, 22, 0, 0, 0, loc).Unix() // 22:00 local

	ws := Warnings(WarnInput{Scenario: meal, Record: &Record{Category: "meal", PV: 1,
		Mandate: Mandate{Limits: map[string]Limit{"budget": {Max: i64p(15000)}}}},
		MySide: 0, Peer: cleanPeer(), Now: t0, Loc: loc,
		Terms: map[string]any{"time": late, "split": "host", "budget": int64(20000), "venue_kind": "home"}})
	codes := warnCodes(ws)
	for _, want := range []string{"private_place", "late_night", "cost_shift", "first_meet", "stranger"} {
		if !slices.Contains(codes, want) {
			t.Fatalf("meal warnings missing %s: %v", want, codes)
		}
	}
	if ws[0].Code != "private_place" || ws[0].Sev != "danger" {
		t.Fatalf("danger must sort first: %+v", ws[0])
	}

	peer := cleanPeer()
	peer.Adult = false
	peer.ScoreN = 0
	ws = Warnings(WarnInput{Scenario: date, Record: dateRecord(), Role: "",
		MySide: 0, Peer: peer, Now: t0, Terms: map[string]any{}})
	codes = warnCodes(ws)
	if !slices.Contains(codes, "age_unverified") || !slices.Contains(codes, "no_history") {
		t.Fatalf("date warnings: %v", codes)
	}
	if ws[0].Code != "age_unverified" || ws[0].Sev != "caution" {
		t.Fatalf("caution sorts before info: %+v", ws[0])
	}
}

func TestWarningsUnknownNeed(t *testing.T) {
	date, _ := Lookup("date", 1)
	h := newHarness(t)
	h.ok(pkB, ref("respond", `,"fields":{"gender":"f","age_band":"30_34"},"via":"agent"`), Responded)
	ws := Warnings(WarnInput{Scenario: date, Record: dateRecord(), Role: "", Session: h.s,
		MySide: 0, Peer: cleanPeer(), Now: t0, Terms: map[string]any{}})
	found := false
	for _, w := range ws {
		if w.Code == "unknown_need" && w.Sev == "info" && w.Ev != nil && w.Ev.Key == "seek_gender" {
			found = true
		}
	}
	if !found {
		t.Fatalf("unknown_need for seek_gender missing: %+v", ws)
	}
}
