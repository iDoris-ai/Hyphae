package intent2

import (
	"reflect"
	"testing"
)

func TestTradeCardAndLimit(t *testing.T) {
	r := mustParse(t, tradeJSON)
	offer, need := r.Card()
	want := map[string]any{
		"item":   "MacBook Air M2 16G/512G",
		"cat":    "laptop",
		"price":  int64(450000),
		"cur":    "cny",
		"nego":   true,
		"method": []string{"meet"},
	}
	if !reflect.DeepEqual(offer, want) {
		t.Fatalf("card offer %#v", offer)
	}
	if len(need) != 1 || !reflect.DeepEqual(need[0], [3]any{"method", "has", "meet"}) {
		t.Fatalf("card need %#v", need)
	}
	lim, ok := r.Limit("price")
	if !ok || lim.Min == nil || *lim.Min != 400000 || lim.Max != nil {
		t.Fatalf("limit %+v %v", lim, ok)
	}
	if _, ok := r.Limit("missing"); ok {
		t.Fatal("missing limit")
	}
}

func TestCheckOutgoing(t *testing.T) {
	r := mustParse(t, tradeJSON)
	if err := r.CheckOutgoing("r1", map[string]any{"battery": int64(91)}); err == nil {
		t.Fatal("battery")
	}
	if err := r.CheckOutgoing("r0", map[string]any{"defects": "A 面有一道划痕"}); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckOutgoing("r0", map[string]any{"spot": "徐家汇地铁站 9 号口"}); err == nil {
		t.Fatal("spot before r1")
	}
	if err := r.CheckOutgoing("r1", map[string]any{"spot": "徐家汇地铁站 9 号口"}); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckOutgoing("r4", map[string]any{"contact": "微信 jason_sh"}); err == nil {
		t.Fatal("contact before confirmed")
	}
	if err := r.CheckOutgoing("confirmed", map[string]any{"contact": "微信 jason_sh"}); err != nil {
		t.Fatal(err)
	}
	if err := r.CheckOutgoing("r0", map[string]any{"item": "other"}); err == nil {
		t.Fatal("wrong value")
	}
	if err := r.CheckOutgoing("r0", map[string]any{"nope": "x"}); err == nil {
		t.Fatal("unknown key")
	}
	// Public keys do not wait for a stage.
	if err := r.CheckOutgoing("r0", map[string]any{"item": "MacBook Air M2 16G/512G", "nego": true}); err != nil {
		t.Fatal(err)
	}

	date := mustParse(t, dateJSON)
	if err := date.CheckOutgoing("confirmed", map[string]any{"income_band": "…"}); err == nil {
		t.Fatal("income_band")
	}
	if err := date.CheckOutgoing("r0", map[string]any{"gender": "m"}); err != nil {
		t.Fatal(err)
	}

	got := r.Sendable("r0")
	for _, k := range []string{"item", "cat", "price", "cur", "nego", "method", "cond", "defects"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("sendable r0 missing %s in %#v", k, got)
		}
	}
	for _, k := range []string{"battery", "spot", "contact"} {
		if _, ok := got[k]; ok {
			t.Fatalf("sendable r0 includes %s", k)
		}
	}
	if _, ok := r.Sendable("confirmed")["contact"]; !ok {
		t.Fatal("contact at confirmed")
	}
	if _, ok := date.Sendable("confirmed")["income_band"]; ok {
		t.Fatal("income never sendable")
	}
}
