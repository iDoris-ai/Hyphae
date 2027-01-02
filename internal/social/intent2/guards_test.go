package intent2

import "testing"

// ParseRecord refuses trailing data; StrictUnmarshal's shape check is what catches it.
func TestParseRecordTrailingData(t *testing.T) {
	if _, err := ParseRecord([]byte(tradeJSON + "\n\t ")); err != nil {
		t.Fatalf("trailing whitespace: %v", err)
	}
	for _, tail := range []string{" {}", "1", `"x"`, "]"} {
		if _, err := ParseRecord([]byte(tradeJSON + tail)); err == nil {
			t.Errorf("trailing %q accepted", tail)
		}
	}
}

// A record whose scenario this binary does not know sends nothing.
func TestSendOKUnknownScenario(t *testing.T) {
	r := mustParse(t, tradeJSON)
	r.Category = "nope"
	requireErr(t, r.CheckOutgoing("r0", map[string]any{"item": "MacBook Air M2 16G/512G"}), "unknown scenario")
	if got := r.Sendable("r4"); len(got) != 0 {
		t.Fatalf("sendable with an unknown scenario: %#v", got)
	}
}

// A non-sensitive field recorded as private passes the dictionary checks and
// is refused by the tier switch itself.
func TestSendOKPrivateField(t *testing.T) {
	r := mustParse(t, tradeJSON)
	r.Offer["inspect"] = FieldDesc{Val: true, Tier: "private", Src: "said"}
	for _, stage := range []string{"r0", "r4", "confirmed"} {
		requireErr(t, r.CheckOutgoing(stage, map[string]any{"inspect": true}), "private field cannot leave the device")
	}
	if _, ok := r.Sendable("r4")["inspect"]; ok {
		t.Fatal("private field sendable")
	}
}

// An unknown tier never reaches the tier switch: tierOK refuses it first.
func TestSendOKUnknownTier(t *testing.T) {
	r := mustParse(t, tradeJSON)
	r.Offer["inspect"] = FieldDesc{Val: true, Tier: "secret", Src: "said"}
	requireErr(t, r.CheckOutgoing("r4", map[string]any{"inspect": true}), "tier is wider")
}

// The reveal-only clause: every reveal-only field of the shipped dictionary is
// widest=confirmed, so tooWide already refuses an earlier reveal; a dictionary
// entry that allowed one must still be held back until confirmed.
func TestSendOKRevealOnlyWaitsForConfirmed(t *testing.T) {
	sc := &Scenario{Category: "x", PV: 1, Fields: map[string]FieldSpec{"contact": spec(TText, "", "r", "r1", "r1", 64)}}
	fd := FieldDesc{Val: "微信 x", Tier: "match_only", Reveal: "r1", Src: "said"}
	requireErr(t, sendOK(sc, "", "contact", "r1", fd), "reveal-only fields wait for confirmed")
	fd.Reveal = "confirmed"
	if err := sendOK(sc, "", "contact", "confirmed", fd); err != nil {
		t.Fatalf("reveal-only at confirmed: %v", err)
	}
	for _, sp := range []Scenario{mealSc(), tradeSc(), dateSc()} {
		for k, f := range sp.Fields {
			if f.RevealOnly && f.Widest != "confirmed" {
				t.Errorf("%s.%s: reveal-only but widest %q", sp.Category, k, f.Widest)
			}
		}
	}
}
