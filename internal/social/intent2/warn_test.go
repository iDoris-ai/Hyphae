package intent2

import (
	"fmt"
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
	chain := true
	return PeerInfo{Key: pkB, Name: "小林", Relation: "stranger",
		Chain: &chain, FirstSeenAt: t0 - 30*24*3600, ScoreAvg: 46, ScoreN: 9, Adult: true}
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

	// price_too_low / no_inspect: shown to the buyer (side B) about the
	// seller's card price and disclosed inspect=false.
	h := sellerHarness(t, 200000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	h.ok(pkA, disclose(1, `"inspect":false`), Disclosing)
	in = WarnInput{Scenario: trade, Record: buyerRecord(), Role: "buy", Session: h.s,
		MySide: 1, Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet"}}
	codes := warnCodes(Warnings(in))
	if !slices.Contains(codes, "price_too_low") || !slices.Contains(codes, "no_inspect") {
		t.Fatalf("buyer vs cheap no-inspect seller: %v", codes)
	}
	// Either source saying false is enough; the evidence names both.
	in.Terms = map[string]any{"method": "meet", "inspect": true}
	nw := Warnings(in)
	i := slices.IndexFunc(nw, func(w Warning) bool { return w.Code == "no_inspect" })
	if i < 0 || !strings.Contains(nw[i].Ev.Quote, "inspect=true") || !strings.Contains(nw[i].Ev.Quote, "inspect=false") {
		t.Fatalf("terms true vs disclosure false: %+v", nw)
	}
}

// sellerHarness: A publishes a trade sell intent listing price; B is the peer.
func sellerHarness(t *testing.T, price int64) *harness {
	t.Helper()
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{"category": `"trade"`, "role": `"sell"`,
		"offer": fmt.Sprintf(`{"item":"MacBook","cat":"laptop","price":%d,"cur":"cny","method":["meet"]}`, price)})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, s: s, n: 1}
}

func TestWarningsTradeSpecRules(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell", MySide: 0, Peer: cleanPeer(), Now: t0}

	// no_inspect is about the seller: the seller never sees it.
	in := seller
	in.Terms = map[string]any{"method": "meet", "inspect": false}
	if codes := warnCodes(Warnings(in)); slices.Contains(codes, "no_inspect") {
		t.Fatalf("seller must not get no_inspect: %v", codes)
	}
	// Buyer with terms inspect=false and no session.
	in = WarnInput{Scenario: trade, Record: buyerRecord(), Role: "buy", MySide: 1, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet", "inspect": false}}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "no_inspect") {
		t.Fatalf("buyer, terms inspect=false: %v", codes)
	}

	// overpay (danger): the deal price is above the seller's list price.
	in = seller
	in.Terms = map[string]any{"method": "meet", "price": int64(450001)}
	ws := Warnings(in)
	if ws[0].Code != "overpay" || ws[0].Sev != "danger" {
		t.Fatalf("seller overpay: %+v", ws)
	}
	in.Terms = map[string]any{"method": "meet", "price": int64(450000)}
	if codes := warnCodes(Warnings(in)); slices.Contains(codes, "overpay") {
		t.Fatalf("list price is not overpay: %v", codes)
	}
	h := sellerHarness(t, 450000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	in = WarnInput{Scenario: trade, Record: buyerRecord(), Role: "buy", Session: h.s, MySide: 1, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet", "price": int64(460000)}}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "overpay") {
		t.Fatalf("buyer overpay: %v", codes)
	}

	// price_too_low uses exact halves: 215000.5 > 215000 for max 430001.
	b := buyerRecord()
	b.Mandate.Limits["price"] = Limit{Max: i64p(430001)}
	h = sellerHarness(t, 215000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	in = WarnInput{Scenario: trade, Record: b, Role: "buy", Session: h.s, MySide: 1, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet"}}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "price_too_low") {
		t.Fatalf("odd max half: %v", codes)
	}

	// A link in trade text is also offplatform_pay (danger, rule), any case.
	in = seller
	in.Terms = map[string]any{"method": "meet"}
	in.PeerText = map[string]string{id(8): "先付定金 HTTPS://pay.example/x"}
	codes := warnCodes(Warnings(in))
	if !slices.Contains(codes, "offplatform_pay") || !slices.Contains(codes, "link_in_text") {
		t.Fatalf("payment link: %v", codes)
	}
	// Non-canonical terms are normalized before the rules run.
	in = seller
	in.Terms = map[string]any{"method": []any{"ship"}, "price": float64(500000)}
	codes = warnCodes(Warnings(in))
	if !slices.Contains(codes, "ship_risk") || !slices.Contains(codes, "high_value") {
		t.Fatalf("non-canonical terms: %v", codes)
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

func TestWarningsMealRules(t *testing.T) {
	meal, _ := Lookup("meal", 1)
	loc := time.FixedZone("CST", 8*3600)
	at := func(h, m, s int) int64 { return time.Date(2026, 12, 12, h, m, s, 0, loc).Unix() }
	friend := cleanPeer()
	friend.Relation = "friend"
	friend.MetBefore = true
	base := WarnInput{Scenario: meal, Record: &Record{Category: "meal", PV: 1}, MySide: 0, Peer: friend, Now: t0, Loc: loc}

	for _, c := range []struct {
		t    int64
		late bool
	}{{at(21, 30, 0), false}, {at(21, 30, 45), true}, {at(1, 0, 0), true}, {at(18, 0, 0), false}} {
		in := base
		in.Terms = map[string]any{"time": c.t}
		if got := slices.Contains(warnCodes(Warnings(in)), "late_night"); got != c.late {
			t.Errorf("late_night at %s: %v", time.Unix(c.t, 0).In(loc).Format("15:04:05"), got)
		}
	}
	// nil Loc falls back to time.Local instead of dropping the warning.
	in := base
	in.Loc = nil
	in.Terms = map[string]any{"time": time.Date(2026, 12, 12, 23, 0, 0, 0, time.Local).Unix()}
	if !slices.Contains(warnCodes(Warnings(in)), "late_night") {
		t.Error("late_night with nil Loc")
	}

	// cost_shift: split is absolute; side B pays on guest.
	in = base
	in.MySide = 1
	in.Terms = map[string]any{"split": "guest"}
	if !slices.Contains(warnCodes(Warnings(in)), "cost_shift") {
		t.Error("side B, split guest must be cost_shift")
	}
	in.Terms = map[string]any{"split": "host"}
	if slices.Contains(warnCodes(Warnings(in)), "cost_shift") {
		t.Error("side B, split host is the peer paying")
	}
	// A said "I treat" in its own offer: split=host is no shift.
	in = base
	in.Record = &Record{Category: "meal", PV: 1, Offer: map[string]FieldDesc{"split": {Val: "host", Tier: "public", Src: "said"}}}
	in.Terms = map[string]any{"split": "host"}
	if slices.Contains(warnCodes(Warnings(in)), "cost_shift") {
		t.Error("own split=host is not a shift")
	}
	// Budget cap from the offer range when there is no limit.
	in = base
	in.Record = &Record{Category: "meal", PV: 1, Offer: map[string]FieldDesc{"budget": {Val: []int64{0, 15000}, Tier: "public", Src: "said"}}}
	in.Terms = map[string]any{"budget": int64(15001)}
	if !slices.Contains(warnCodes(Warnings(in)), "cost_shift") {
		t.Error("budget over own offer cap")
	}

	// first_meet: no meeting record, even with a friend.
	in = base
	in.Peer.MetBefore = false
	if !slices.Contains(warnCodes(Warnings(in)), "first_meet") {
		t.Error("friend never met: first_meet")
	}
	// A friend we met, with nothing else: a non-nil empty list.
	in = base
	if ws := Warnings(in); ws == nil || len(ws) != 0 {
		t.Errorf("want empty non-nil, got %#v", ws)
	}

	// A link in terms text proposed by the peer, and a deterministic order.
	in = base
	in.Terms = map[string]any{"venue": "见 www.example.cn"}
	in.PeerText = map[string]string{id(9): "http://a.example", id(8): "http://b.example"}
	ws := Warnings(in)
	var evs []string
	for _, w := range ws {
		if w.Code == "link_in_text" {
			evs = append(evs, w.Ev.Event+"/"+w.Ev.Key)
		}
	}
	want := []string{"/venue", id(8) + "/text", id(9) + "/text"}
	if !slices.Equal(evs, want) {
		t.Fatalf("link evidence order: %v", evs)
	}
	if slices.Contains(warnCodes(ws), "offplatform_pay") {
		t.Fatal("offplatform_pay is trade only")
	}
}

func TestWarningsNewIdentityUnseen(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	peer := cleanPeer()
	peer.FirstSeenAt = 0
	peer.ScoreN = 0
	ws := Warnings(WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell", Peer: peer, Now: t0,
		Terms: map[string]any{"method": "meet"}})
	if !slices.Contains(warnCodes(ws), "new_identity") {
		t.Fatalf("never seen, no ratings: %v", warnCodes(ws))
	}
}

func TestWarningsRound2(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	date, _ := Lookup("date", 1)
	seller := WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell", MySide: 0, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet"}}
	// Bare domains with any TLD and a full-width dot are links too.
	for _, txt := range []string{"定金 pay.escrow.vip/a", "pay。com", "去 shop.app 下单"} {
		in := seller
		in.PeerText = map[string]string{id(8): txt}
		if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "offplatform_pay") {
			t.Errorf("%q: %v", txt, codes)
		}
	}
	// Links inside a disclosed text list (date interests).
	h := newHarness(t)
	h.ok(pkB, ref("respond", `,"fields":{"interests":["https://a.cn/x"]},"via":"agent"`), Responded)
	ws := Warnings(WarnInput{Scenario: date, Record: dateRecord(), Session: h.s, MySide: 0, Peer: cleanPeer(), Now: t0})
	if !slices.Contains(warnCodes(ws), "link_in_text") {
		t.Fatalf("link in list: %v", warnCodes(ws))
	}
	// overpay for the seller uses the list price the peer saw (the card).
	h = sellerHarness(t, 450000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	r := sellerRecord()
	r.Offer["price"] = FieldDesc{Val: int64(500000), Tier: "public", Src: "said"} // changed locally later
	in := WarnInput{Scenario: trade, Record: r, Role: "sell", Session: h.s, MySide: 0, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet", "price": int64(460000)}}
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "overpay") {
		t.Fatalf("seller overpay vs card price: %v", codes)
	}
}

func TestWarningsRound3Links(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := WarnInput{Scenario: trade, Record: sellerRecord(), Role: "sell", MySide: 0, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet"}}
	for txt, want := range map[string]bool{
		"定金 ｐａｙ．ｃｏｍ": true, "pay .com": true, "pay . cn": true,
		"说明书 README.md": false, "看一下 Node.js": false, "去商场. Then 吃饭": false,
	} {
		in := seller
		in.PeerText = map[string]string{id(8): txt}
		if got := slices.Contains(warnCodes(Warnings(in)), "offplatform_pay"); got != want {
			t.Errorf("%q: offplatform_pay=%v", txt, got)
		}
	}
	// A link the peer put in the spot stays flagged after my counter that
	// only changed the price.
	h := sellerHarness(t, 450000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	p := h.ok(pkB, proposeTerms(`{"price":420000,"cur":"cny","method":"meet","spot":"徐汇站 www.pay.example/a"}`), Proposing)
	h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"price":430000}`), Proposing)
	_, terms, _, _ := h.s.CurrentProposal()
	in := seller
	in.Session, in.Terms = h.s, terms
	if codes := warnCodes(Warnings(in)); !slices.Contains(codes, "offplatform_pay") {
		t.Fatalf("link kept through my counter: %v", codes)
	}
}

func TestWarningsFriendsOnlyAndSeparators(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	r := sellerRecord()
	r.Mandate.Gate.FriendsOnly = true
	ws := Warnings(WarnInput{Scenario: trade, Record: r, Role: "sell", Peer: cleanPeer(), Now: t0, Terms: map[string]any{"method": "meet"}})
	if ws[0].Code != "friends_only" || ws[0].Sev != "block" {
		t.Fatalf("friends_only: %+v", ws)
	}
	for _, c := range warnCodes(ws) {
		if c == "no_chain" || c == "low_score" {
			t.Fatalf("no chain/score warnings in the trial: %v", warnCodes(ws))
		}
	}
	if got := cleanText("a\u2028b\u2029c", -1); got != "abc" {
		t.Fatalf("Zl/Zp not stripped: %q", got)
	}
}

// The same linked text in the peer view and the terms warns once.
func TestWarningsLinkDedup(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	h := sellerHarness(t, 450000)
	h.ok(pkB, ref("respond", `,"fields":{"method":["meet"]},"via":"agent"`), Responded)
	h.ok(pkA, disclose(1, `"defects":"见 www.pay.example/a"`), Disclosing)
	ws := Warnings(WarnInput{Scenario: trade, Record: buyerRecord(), Role: "buy", Session: h.s, MySide: 1, Peer: cleanPeer(), Now: t0,
		Terms: map[string]any{"method": "meet", "defects": "见 www.pay.example/a"}})
	n := 0
	for _, w := range ws {
		if w.Code == "offplatform_pay" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("offplatform_pay %d times: %v", n, warnCodes(ws))
	}
}
