package intent2

import (
	"slices"
	"testing"
)

func TestCheckTermsPriceLimits(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := sellerRecord() // price.min = 400000

	// 4000 exactly at the seller's min: not over. 3999: over.
	over, err := CheckTerms(seller, trade, map[string]any{"price": int64(400000), "method": []string{"meet"}})
	if err != nil || len(over) != 0 {
		t.Fatalf("4000 vs min 4000: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(seller, trade, map[string]any{"price": int64(399900), "method": []string{"meet"}})
	if err != nil || !slices.Equal(over, []string{"price"}) {
		t.Fatalf("3999 vs min 4000: over=%v err=%v", over, err)
	}
	// Buyer side uses max.
	buyer := buyerRecord() // price.max = 430000
	over, err = CheckTerms(buyer, trade, map[string]any{"price": int64(430000)})
	if err != nil || len(over) != 0 {
		t.Fatalf("4300 vs max 4300: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(buyer, trade, map[string]any{"price": int64(430100)})
	if err != nil || !slices.Equal(over, []string{"price"}) {
		t.Fatalf("4301 vs max 4300: over=%v err=%v", over, err)
	}
}

func TestCheckTermsShipAlwaysOver(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := sellerRecord()
	over, err := CheckTerms(seller, trade, map[string]any{"method": []string{"ship"}, "price": int64(450000)})
	if err != nil || !slices.Equal(over, []string{"method"}) {
		t.Fatalf("ship must be over: over=%v err=%v", over, err)
	}
}

func TestCheckTermsValidationAndNeeds(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	buyer := buyerRecord() // need inspect = true

	// Unknown key and non-terms field are errors.
	if _, err := CheckTerms(buyer, trade, map[string]any{"foo": 1}); err == nil {
		t.Fatal("unknown key must error")
	}
	if _, err := CheckTerms(buyer, trade, map[string]any{"item": "x"}); err == nil {
		t.Fatal("offer-only field must error")
	}
	// Value failing the dictionary check is an error.
	if _, err := CheckTerms(buyer, trade, map[string]any{"price": "4300"}); err == nil {
		t.Fatal("wrong type must error")
	}
	// A term violating the record's own need on the same key is over.
	over, err := CheckTerms(buyer, trade, map[string]any{"inspect": false})
	if err != nil || !slices.Equal(over, []string{"inspect"}) {
		t.Fatalf("inspect=false vs need inspect=true: over=%v err=%v", over, err)
	}
}

func TestCheckTermsWindowAndParty(t *testing.T) {
	meal, _ := Lookup("meal", 1)
	r := &Record{
		V: 1, IID: "3f2c41d07a6e4b1f8c3d5e6f70812a9b", Category: "meal", PV: 1,
		Summary: "周六晚徐汇火锅", ExpiresAt: t0 + 30*24*3600,
		Window: &Window{From: t0, To: t0 + 7*24*3600},
		Party:  &Party{Min: 3, Max: 4},
		Mandate: Mandate{Auto: "accept", Limits: map[string]Limit{
			"budget": {Max: i64p(15000)}, "window": {From: i64p(t0), To: i64p(t0 + 7*24*3600)}}},
	}
	// time outside the record window / mandate window; party outside record party; budget over max.
	over, err := CheckTerms(r, meal, map[string]any{"time": t0 + 8*24*3600})
	if err != nil || !slices.Equal(over, []string{"time"}) {
		t.Fatalf("time outside window: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"party": int64(5)})
	if err != nil || !slices.Equal(over, []string{"party"}) {
		t.Fatalf("party 5 > max 4: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"budget": []int64{0, 15001}})
	if err != nil || !slices.Equal(over, []string{"budget"}) {
		t.Fatalf("budget over max: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"time": t0 + 3600, "party": int64(3), "budget": []int64{0, 15000}})
	if err != nil || len(over) != 0 {
		t.Fatalf("in-range terms: over=%v err=%v", over, err)
	}
}

func TestAutoAllows(t *testing.T) {
	r := sellerRecord() // auto = accept
	for _, step := range []string{"disclose", "propose", "accept"} {
		if !AutoAllows(r, step) {
			t.Errorf("accept must allow %s", step)
		}
	}
	for _, step := range []string{"confirm", "reveal", "bogus"} {
		if AutoAllows(r, step) {
			t.Errorf("accept must not allow %s", step)
		}
	}
	d := dateRecord() // auto = disclose
	if !AutoAllows(d, "disclose") || AutoAllows(d, "propose") || AutoAllows(d, "accept") {
		t.Error("disclose must allow only disclose")
	}
}

func TestSingleValuedTerms(t *testing.T) {
	sc, _ := Lookup("trade", 1)
	r := &Record{Need: []Constraint{{K: "method", Op: "has", V: "meet", Tier: "public", Src: "said"}}}
	over, err := CheckTerms(r, sc, map[string]any{"method": "meet", "price": int64(420000), "cur": "cny"})
	if err != nil || len(over) != 0 {
		t.Fatalf("method meet: over=%v err=%v", over, err)
	}
	if over, err := CheckTerms(r, sc, map[string]any{"method": "ship"}); err != nil || !slices.Contains(over, "method") {
		t.Fatalf("method ship: over=%v err=%v", over, err)
	}
	meal, _ := Lookup("meal", 1)
	if _, err := CheckTerms(&Record{}, meal, map[string]any{"budget": int64(15000)}); err != nil {
		t.Fatalf("meal budget upper bound: %v", err)
	}
}
