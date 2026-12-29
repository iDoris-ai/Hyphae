package intent2

import (
	"strings"
	"testing"
)

func parseCard(t *testing.T, over map[string]string) *Intent {
	t.Helper()
	m, err := Parse(env(1, pkA, t0, intentBody(over)))
	if err != nil {
		t.Fatalf("parse %v: %v", over, err)
	}
	return m.Body.(*Intent)
}

// A received card is checked against its dictionary: offer and need keys and
// values, and the same geo cap publish applies.
func TestCheckCardAgainstDictionary(t *testing.T) {
	trade := map[string]string{"category": `"trade"`, "role": `"sell"`}
	with := func(base map[string]string, k, v string) map[string]string {
		out := map[string]string{k: v}
		for bk, bv := range base {
			if bk != k {
				out[bk] = bv
			}
		}
		return out
	}
	good := []map[string]string{
		with(trade, "offer", `{"item":"MacBook","cat":"laptop","price":450000,"cur":"cny","method":["meet"]}`),
		with(trade, "need", `[["method","has","meet"]]`),
		with(trade, "geo", `"wtw3e"`),
		{"category": `"date"`, "offer": `{"seek":"friend"}`, "geo": `"wtw3"`},
		{"geo": `"wtw3e"`, "offer": `{"cuisine":["hotpot"],"budget":[0,15000]}`},
	}
	for _, over := range good {
		b := parseCard(t, over)
		sc, _ := Lookup(b.Category, b.PV)
		if err := sc.CheckCard(b); err != nil {
			t.Errorf("%v: %v", over, err)
		}
	}
	bad := []map[string]string{
		with(trade, "offer", `{"item":"MacBook","cond":"mint"}`),               // not in the enum
		with(trade, "offer", `{"item":"MacBook","color":"red"}`),               // unknown key
		with(trade, "offer", `{"item":"MacBook","contact":"wx"}`),              // reveal-only
		with(trade, "offer", `{"item":"MacBook","spot":"metro"}`),              // terms-only
		with(trade, "offer", `{"item":"MacBook","price":"450000"}`),            // wrong type
		with(trade, "need", `[["color","=","red"]]`),                           // unknown key
		with(trade, "need", `[["contact","=","wx"]]`),                          // reveal-only
		with(trade, "need", `[["cond","=","mint"]]`),                           // value not in the enum
		with(trade, "need", `[["item","=","MacBook"]]`),                        // free text does not match
		with(trade, "geo", `"wtw3e9"`),                                         // 6 > 5
		{"category": `"date"`, "offer": `{"religion":"x"}`},                    // sensitive
		{"category": `"date"`, "need": `[["religion","=","x"]]`},               // sensitive
		{"category": `"date"`, "offer": `{"seek":"friend"}`, "geo": `"wtw3e"`}, // 5 > 4
		{"offer": `{"cuisine":["hotpot"],"diet":["halal"]}`},                   // diet is never public (widest r0)
		{"category": `"date"`, "need": `[["age_band",">=","25_29"]]`},          // age_band is not a public constraint
	}
	for _, over := range bad {
		b := parseCard(t, over)
		sc, _ := Lookup(b.Category, b.PV)
		if err := sc.CheckCard(b); err == nil {
			t.Errorf("%v: card accepted", over)
		}
	}
	if GeoMax("trade") != 5 || GeoMax("meal") != 5 || GeoMax("date") != 4 {
		t.Fatal("GeoMax")
	}
}

// confirmedTrade drives the trade harness to Confirmed with no proposal.
func confirmedTrade(t *testing.T) *harness {
	t.Helper()
	h := tradeHarness(t)
	h.ok(pkB, respond2(`"inspect":true`), Responded)
	h.ok(pkA, acceptNoProp, Responded)
	h.ok(pkB, acceptNoProp, Matched)
	h.ok(pkA, confirmNoProp, Matched)
	h.ok(pkB, confirmNoProp, Confirmed)
	return h
}

// A reveal carries only reveal-only fields with valid values; anything else
// voids it, and it never reaches Revealed.
func TestRevealOnlyRevealOnlyFields(t *testing.T) {
	h := confirmedTrade(t)
	for _, fields := range []string{
		`{"cond":"good"}`,                               // an offer field, not reveal-only
		`{"spot":"metro exit 9"}`,                       // terms-only
		`{"color":"red"}`,                               // unknown
		`{"contact":"` + strings.Repeat("x", 65) + `"}`, // over 64 runes
		`{"contact":"wx","cond":"good"}`,                // one bad key voids the whole reveal
	} {
		h.bad(pkA, t0+10, ref("reveal", `,"fields":`+fields), ErrVoid)
	}
	if h.s.Revealed(0) != nil {
		t.Fatal("a void reveal reached Revealed")
	}
	h.ok(pkA, ref("reveal", `,"fields":{"contact":"wx"}`), Confirmed)
	if h.s.Revealed(0)["contact"] != "wx" {
		t.Fatalf("revealed %v", h.s.Revealed(0))
	}
}

// The reveal check is part of the fold: every arrival order gives the same
// verdict on a bad reveal and a good one.
func TestRevealCheckInFold(t *testing.T) {
	card, err := Parse(env(1, pkA, t0, intentBody(map[string]string{"category": `"trade"`, "role": `"sell"`,
		"offer": `{"item":"MacBook","cat":"laptop","price":450000,"cur":"cny","method":["meet"]}`})))
	if err != nil {
		t.Fatal(err)
	}
	msgs := []Message{
		parseMsg(t, 2, pkB, t0+1, respond2(`"inspect":true`)),
		parseMsg(t, 3, pkA, t0+2, acceptNoProp),
		parseMsg(t, 4, pkB, t0+3, acceptNoProp),
		parseMsg(t, 5, pkA, t0+4, confirmNoProp),
		parseMsg(t, 6, pkB, t0+5, confirmNoProp),
		parseMsg(t, 7, pkA, t0+6, ref("reveal", `,"fields":{"cond":"good"}`)),
		parseMsg(t, 8, pkB, t0+7, ref("reveal", `,"fields":{"contact":"wx"}`)),
	}
	permute(msgs[3:], func(order []Message) {
		all := append(append([]Message{}, msgs[:3]...), order...)
		s, err := Fold(card, pkB, all, t0+100)
		if err != nil || s.State() != Confirmed || s.Revealed(0) != nil || s.Revealed(1)["contact"] != "wx" {
			t.Fatalf("%s: state %d revealed %v / %v err %v", ids(all), s.State(), s.Revealed(0), s.Revealed(1), err)
		}
	})
}

// Terms-only keys travel only in a propose: a respond or disclose carrying
// one is void, as is the respond carrying a time.
func TestRespondDiscloseRefuseTermsOnly(t *testing.T) {
	h := tradeHarness(t)
	h.bad(pkB, t0+10, respond2(`"spot":"metro exit 9"`), ErrVoid)
	h.bad(pkB, t0+10, respond2(`"inspect":true,"time":1700003600`), ErrVoid)
	h.ok(pkB, respond2(`"inspect":true`), Responded)
	h.bad(pkA, t0+10, disclose(1, `"cond":"good","spot_kind":"metro"`), ErrVoid)
	if _, ok := h.s.View(0)["spot_kind"]; ok {
		t.Fatal("a terms-only key reached the view")
	}
	h.ok(pkA, disclose(1, `"cond":"good"`), Disclosing)
}

// The send side matches: only reveal-only fields go in the reveal message,
// even if the record gives another field reveal=confirmed.
func TestCheckOutgoingRevealOnlyAtConfirmed(t *testing.T) {
	r := mustParse(t, tradeJSON)
	r.Offer["proof"] = FieldDesc{Val: true, Tier: "match_only", Reveal: "confirmed", Src: "said"}
	if err := r.CheckOutgoing("confirmed", map[string]any{"proof": true}); err == nil {
		t.Fatal("proof (not reveal-only) passed for the reveal message")
	}
	if _, ok := r.Sendable("confirmed")["proof"]; ok {
		t.Fatal("proof listed as sendable in the reveal")
	}
	if _, ok := r.Sendable("confirmed")["contact"]; !ok {
		t.Fatal("contact should go in the reveal")
	}
}
