package intent2

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestCheckTermsPriceLimits(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := sellerRecord() // price.min = 400000

	// 4000 exactly at the seller's min: not over. 3999: over.
	tm := t0 + 3600 // inside the seller's mandate window
	over, err := CheckTerms(seller, trade, map[string]any{"price": int64(400000), "method": "meet", "time": tm})
	if err != nil || len(over) != 0 {
		t.Fatalf("4000 vs min 4000: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(seller, trade, map[string]any{"price": int64(399900), "method": "meet", "time": tm})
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
	over, err := CheckTerms(seller, trade, map[string]any{"method": "ship", "price": int64(450000), "time": t0 + 3600})
	if !errors.Is(err, ErrNeedFail) || !slices.Equal(over, []string{"method"}) { // also against need method has meet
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
	// A term violating the record's own need on the same key is a hard failure.
	over, err := CheckTerms(buyer, trade, map[string]any{"inspect": false, "price": int64(420000)})
	if !errors.Is(err, ErrNeedFail) || len(over) != 0 {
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
	over, err := CheckTerms(r, meal, map[string]any{"time": t0 + 8*24*3600, "budget": int64(15000), "party": int64(3)})
	if err != nil || !slices.Equal(over, []string{"time"}) {
		t.Fatalf("time outside window: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"party": int64(5), "time": t0 + 3600, "budget": int64(15000)})
	if err != nil || !slices.Equal(over, []string{"party"}) {
		t.Fatalf("party 5 > max 4: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"budget": int64(15001), "time": t0 + 3600, "party": int64(3)})
	if err != nil || !slices.Equal(over, []string{"budget"}) {
		t.Fatalf("budget over max: over=%v err=%v", over, err)
	}
	over, err = CheckTerms(r, meal, map[string]any{"time": t0 + 3600, "party": int64(3), "budget": int64(15000)})
	if err != nil || len(over) != 0 {
		t.Fatalf("in-range terms: over=%v err=%v", over, err)
	}
}

func TestAutoAllows(t *testing.T) {
	r := sellerRecord() // auto = accept
	for _, step := range []string{"disclose", "propose", "accept"} {
		if !AutoAllows(r, step, "stranger") {
			t.Errorf("accept must allow %s", step)
		}
	}
	for _, step := range []string{"confirm", "reveal", "bogus"} {
		if AutoAllows(r, step, "stranger") {
			t.Errorf("accept must not allow %s", step)
		}
	}
	d := dateRecord() // auto = disclose
	if !AutoAllows(d, "disclose", "stranger") || AutoAllows(d, "propose", "stranger") || AutoAllows(d, "accept", "stranger") {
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
	if over, err := CheckTerms(r, sc, map[string]any{"method": "ship"}); !errors.Is(err, ErrNeedFail) || !slices.Contains(over, "method") {
		t.Fatalf("method ship: over=%v err=%v", over, err)
	}
	meal, _ := Lookup("meal", 1)
	if _, err := CheckTerms(&Record{}, meal, map[string]any{"budget": int64(15000)}); err != nil {
		t.Fatalf("meal budget upper bound: %v", err)
	}
}

// Non-canonical numbers (int, float64, json.Number from a plain decode) must
// be checked like int64: limits, window and party cannot be skipped.
func TestCheckTermsNormalizesValues(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	seller := sellerRecord() // price.min = 400000, window t0..t0+7d
	for _, price := range []any{399900, float64(399900), json.Number("399900")} {
		over, err := CheckTerms(seller, trade, map[string]any{"price": price, "method": "meet", "time": t0 + 3600})
		if err != nil || !slices.Equal(over, []string{"price"}) {
			t.Fatalf("price %T below min: over=%v err=%v", price, over, err)
		}
	}
	over, err := CheckTerms(seller, trade, map[string]any{"price": 420000, "method": "meet", "time": json.Number(fmt.Sprint(t0 + 8*24*3600))})
	if err != nil || !slices.Equal(over, []string{"time"}) {
		t.Fatalf("json.Number time outside window: over=%v err=%v", over, err)
	}
	meal, _ := Lookup("meal", 1)
	r := &Record{Category: "meal", PV: 1, Party: &Party{Min: 3, Max: 4}}
	if over, err := CheckTerms(r, meal, map[string]any{"party": 5}); err != nil || !slices.Equal(over, []string{"party"}) {
		t.Fatalf("int party: over=%v err=%v", over, err)
	}
	// A list method from a plain JSON decode is not a single value.
	if _, err := CheckTerms(seller, trade, map[string]any{"method": []any{"ship"}}); err == nil {
		t.Fatal("list method term must error")
	}
}

// A bounded term that is missing is over: no price, no time.
func TestCheckTermsMissingBoundedKey(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	over, err := CheckTerms(sellerRecord(), trade, map[string]any{"method": "meet", "cur": "cny"})
	if err != nil || !slices.Equal(over, []string{"price", "time"}) {
		t.Fatalf("missing price/time: over=%v err=%v", over, err)
	}
	// The record's own window and party bound time and party too.
	meal, _ := Lookup("meal", 1)
	r := &Record{Window: &Window{From: t0, To: t0 + 3600}, Party: &Party{Min: 3, Max: 4}}
	if over, err := CheckTerms(r, meal, map[string]any{"split": "aa"}); err != nil || !slices.Equal(over, []string{"party", "time"}) {
		t.Fatalf("missing party/time: over=%v err=%v", over, err)
	}
}

// Scalar ops compare the term as is; has / overlap lift it; free text and
// list fields given as a bare string are handled per the spec.
func TestCheckTermsNeedOps(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	ne := &Record{Need: []Constraint{{K: "method", Op: "!=", V: "meet", Tier: "public", Src: "said"}}}
	if _, err := CheckTerms(ne, trade, map[string]any{"method": "meet"}); !errors.Is(err, ErrNeedFail) {
		t.Fatalf("method != meet must not pass a meet term: %v", err)
	}
	txt := &Record{Need: []Constraint{{K: "spot", Op: "=", V: "x", Tier: "public", Src: "said"}}}
	if over, err := CheckTerms(txt, trade, map[string]any{"spot": "徐家汇"}); err != nil || len(over) != 0 {
		t.Fatalf("free text need is not matched: over=%v err=%v", over, err)
	}
	meal, _ := Lookup("meal", 1)
	if _, err := CheckTerms(&Record{}, meal, map[string]any{"cuisine": "hotpot"}); err == nil {
		t.Fatal("cuisine term must be a list")
	}
}

// Single-valued terms meet the record's needs in their offer shape, and a
// meal budget range term is not a single upper bound.
func TestCheckTermsNeedOnSingleValue(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	r := &Record{Need: []Constraint{{K: "method", Op: "overlap", V: []string{"meet", "ship"}, Tier: "public", Src: "said"}}}
	if over, err := CheckTerms(r, trade, map[string]any{"method": "meet"}); err != nil || len(over) != 0 {
		t.Fatalf("meet vs overlap need: over=%v err=%v", over, err)
	}
	meal, _ := Lookup("meal", 1)
	rm := &Record{Need: []Constraint{{K: "budget", Op: "overlap", V: []int64{10000, 20000}, Tier: "public", Src: "said"}}}
	if over, err := CheckTerms(rm, meal, map[string]any{"budget": int64(15000)}); err != nil || len(over) != 0 {
		t.Fatalf("budget cap vs overlap need: over=%v err=%v", over, err)
	}
	if _, err := CheckTerms(rm, meal, map[string]any{"budget": []int64{0, 15000}}); err == nil {
		t.Fatal("range budget term must error")
	}
}

// Errors come in key order, whatever the map order.
func TestCheckTermsErrorOrder(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	terms := map[string]any{"zz": 1, "aa": 1, "mm": 1, "item": "x"}
	_, err := CheckTerms(sellerRecord(), trade, terms)
	want := err.Error()
	for range 20 {
		if _, err := CheckTerms(sellerRecord(), trade, terms); err.Error() != want {
			t.Fatalf("error order changed: %q vs %q", err, want)
		}
	}
	if !strings.HasPrefix(want, `term "aa"`) {
		t.Fatalf("errors not sorted: %q", want)
	}
}

// AutoAllows is capped by the scenario's MaxAuto even if the record says more.
func TestAutoAllowsScenarioCap(t *testing.T) {
	d := dateRecord()
	d.Mandate.Auto = "accept" // date allows disclose at most
	if !AutoAllows(d, "disclose", "stranger") || AutoAllows(d, "propose", "stranger") || AutoAllows(d, "accept", "stranger") {
		t.Error("date must cap auto at disclose")
	}
	if AutoAllows(&Record{Category: "nope", PV: 1, Mandate: Mandate{Auto: "accept"}}, "disclose", "stranger") {
		t.Error("unknown scenario must allow nothing")
	}
}

// A budget cap must lie inside the need's range (overlap) or meet <= / >=;
// outside it is a hard failure, not over_limit.
func TestCheckTermsBudgetCap(t *testing.T) {
	meal, _ := Lookup("meal", 1)
	ov := &Record{Need: []Constraint{{K: "budget", Op: "overlap", V: []int64{0, 15000}, Tier: "public", Src: "said"}}}
	for cap, ok := range map[int64]bool{0: true, 15000: true, 15001: false, 9999900: false} {
		over, err := CheckTerms(ov, meal, map[string]any{"budget": cap})
		if (err == nil) != ok || len(over) != 0 {
			t.Errorf("cap %d vs overlap [0,15000]: over=%v err=%v", cap, over, err)
		}
	}
	le := &Record{Need: []Constraint{{K: "budget", Op: "<=", V: int64(20000), Tier: "public", Src: "said"}}}
	if _, err := CheckTerms(le, meal, map[string]any{"budget": int64(15000)}); err != nil {
		t.Errorf("cap 15000 <= 20000: %v", err)
	}
	if _, err := CheckTerms(le, meal, map[string]any{"budget": int64(20001)}); !errors.Is(err, ErrNeedFail) {
		t.Errorf("cap 20001 <= 20000: %v", err)
	}
}

// gate.friends_only: nothing is automatic with a non-friend.
func TestAutoAllowsFriendsOnly(t *testing.T) {
	r := sellerRecord()
	r.Mandate.Gate.FriendsOnly = true
	if AutoAllows(r, "disclose", "stranger") || !AutoAllows(r, "accept", "friend") {
		t.Error("friends_only must allow only friends")
	}
}
