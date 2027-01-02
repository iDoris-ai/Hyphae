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

// Records that skipped Validate still cannot leak through the projection.
func TestProjectionDefense(t *testing.T) {
	r := mustParse(t, dateJSON)
	r.Need = append(r.Need,
		Constraint{K: "seek_gender", Op: "=", V: "f", Tier: "public", Src: "said"},
		Constraint{K: "age_band", Op: "=", V: "30_34", Tier: "public", Src: "said"},
		Constraint{K: "photo", Op: "=", V: "x", Tier: "public", Src: "said"},
		Constraint{K: "seek", Op: "=", V: "partner", Tier: "public", Src: "said"})
	r.Offer["income_band"] = FieldDesc{Val: "high", Tier: "public", Src: "said"}
	r.Offer["religion"] = FieldDesc{Val: "x", Tier: "match_only", Reveal: "r0", Src: "said"}
	r.Offer["edu"] = FieldDesc{Val: "phd", Tier: "public", Src: "said"}
	r.Offer["intro"] = FieldDesc{Val: "hi", Tier: "match_only", Src: "said"}
	offer, need := r.Card()
	if len(need) != 1 || need[0][0] != "seek" {
		t.Fatalf("card need %#v", need)
	}
	for _, k := range []string{"income_band", "edu", "religion", "gender"} {
		if _, ok := offer[k]; ok {
			t.Errorf("card offer leaks %s", k)
		}
	}
	for _, k := range []string{"income_band", "religion", "edu", "intro"} {
		if err := r.CheckOutgoing("r4", map[string]any{k: r.Offer[k].Val}); err == nil {
			t.Errorf("%s must not be sendable", k)
		}
	}

	tr := mustParse(t, tradeJSON)
	tr.Offer["contact"] = FieldDesc{Val: "微信 x", Tier: "public", Src: "said"}
	tr.Offer["time"] = FieldDesc{Val: int64(5), Tier: "public", Src: "said"}
	c := 50
	tr.Offer["proof"] = FieldDesc{Val: true, Tier: "public", Src: "inferred", Conf: &c}
	tr.Offer["nego"] = FieldDesc{Val: true, Tier: "public", Src: "guess"}
	offer, _ = tr.Card()
	for _, k := range []string{"contact", "time", "proof", "nego"} {
		if _, ok := offer[k]; ok {
			t.Errorf("trade card leaks %s", k)
		}
		if err := tr.CheckOutgoing("r0", map[string]any{k: tr.Offer[k].Val}); err == nil {
			t.Errorf("trade %s must not be sendable", k)
		}
	}
}

func TestRevealStageAndCopies(t *testing.T) {
	r := mustParse(t, tradeJSON)
	// Stage "confirmed" is the reveal message: only reveal=confirmed fields.
	if err := r.CheckOutgoing("confirmed", map[string]any{"defects": "A 面有一道划痕"}); err == nil {
		t.Fatal("r0 field in a reveal")
	}
	if err := r.CheckOutgoing("confirmed", map[string]any{"item": "MacBook Air M2 16G/512G"}); err == nil {
		t.Fatal("public field in a reveal")
	}
	if got := r.Sendable("confirmed"); len(got) != 1 || got["contact"] != "微信 jason_sh" {
		t.Fatalf("sendable confirmed %#v", got)
	}
	if _, ok := r.Sendable("r4")["contact"]; ok {
		t.Fatal("contact at r4")
	}
	if err := r.CheckOutgoing("garbage", map[string]any{"item": "MacBook Air M2 16G/512G"}); err == nil {
		t.Fatal("unknown stage")
	}
	if err := r.CheckOutgoing("r0", map[string]any{"item": "MacBook Air M2 16G/512G"}); err != nil {
		t.Fatal(err)
	}
	// match_only without reveal never leaves.
	fd := r.Offer["cond"]
	fd.Reveal = ""
	r.Offer["cond"] = fd
	if err := r.CheckOutgoing("r4", map[string]any{"cond": "good"}); err == nil {
		t.Fatal("match_only without reveal")
	}
	// Returned lists are copies.
	offer, need := r.Card()
	offer["method"].([]string)[0] = "ship"
	r.Sendable("r0")["method"].([]string)[0] = "ship"
	if !EqualValue(r.Offer["method"].Val, []string{"meet"}) {
		t.Fatal("card aliases the record")
	}
	_ = need
}

func TestProjectionRound2(t *testing.T) {
	m := mustParse(t, mealJSON)
	m.Offer["venue"] = FieldDesc{Val: "我家 3 号楼", Tier: "match_only", Reveal: "r0", Src: "said"}
	m.Offer["venue_kind"] = FieldDesc{Val: "home", Tier: "match_only", Reveal: "r0", Src: "said"}
	for _, k := range []string{"venue", "venue_kind"} {
		if _, ok := m.Sendable("r4")[k]; ok {
			t.Errorf("terms-only %s sendable", k)
		}
	}

	tr := mustParse(t, tradeJSON)
	tr.Need = append(tr.Need,
		Constraint{K: "method", Op: "has", V: "ship", Tier: "public", Src: "guess"},
		Constraint{K: "price", Op: ">>", V: int64(1), Tier: "public", Src: "said"},
		Constraint{K: "defects", Op: "=", V: "无", Tier: "public", Src: "said"})
	if _, need := tr.Card(); len(need) != 1 {
		t.Fatalf("card need %#v", need)
	}
	// Must-disclose fields: never held back to the reveal, never default-sourced.
	fd := tr.Offer["cond"]
	fd.Reveal = "confirmed"
	tr.Offer["cond"] = fd
	if err := tr.CheckOutgoing("confirmed", map[string]any{"cond": "good"}); err == nil {
		t.Fatal("cond held to reveal")
	}

	d := mustParse(t, dateJSON)
	d.Offer["geo"] = FieldDesc{Val: "wtw3smxyz", Tier: "public", Src: "said"}
	fd = d.Offer["gender"]
	fd.Src = "default"
	d.Offer["gender"] = fd
	d.Need = append(d.Need, Constraint{K: "geo", Op: "=", V: "wtw3smxyz", Tier: "public", Src: "said"})
	offer, need := d.Card()
	if _, ok := offer["geo"]; ok || len(need) != 0 {
		t.Fatalf("fine geo on card: %#v %#v", offer, need)
	}
	if err := d.CheckOutgoing("r0", map[string]any{"gender": "m"}); err == nil {
		t.Fatal("default-sourced gender sent")
	}

	// Limit hands out copies.
	lim, _ := tr.Limit("price")
	*lim.Min = 1
	if l, _ := tr.Limit("price"); *l.Min != 400000 {
		t.Fatal("Limit aliases the mandate")
	}
	// Need lists on the card are copies too.
	dd := mustParse(t, dateJSON)
	dd.Need = append(dd.Need, Constraint{K: "interests", Op: "overlap", V: []string{"徒步"}, Tier: "public", Src: "said"})
	_, need = dd.Card()
	need[0][2].([]string)[0] = "x"
	if !EqualValue(dd.Need[2].V, []string{"徒步"}) {
		t.Fatal("card need aliases the record")
	}
}

func TestSendBadTierReveal(t *testing.T) {
	d := mustParse(t, dateJSON)
	fd := d.Offer["gender"]
	fd.Reveal = "public"
	d.Offer["gender"] = fd
	if offer, _ := d.Card(); offer["gender"] != nil {
		t.Fatal("match_only reveal=public on card")
	}
	if err := d.CheckOutgoing("r0", map[string]any{"gender": "m"}); err == nil {
		t.Fatal("match_only reveal=public sendable")
	}
}

func TestCardNeedDefaultSource(t *testing.T) {
	r := mustParse(t, tradeJSON)
	r.Need[0].Src = "default"
	if _, need := r.Card(); len(need) != 0 {
		t.Fatalf("default-sourced public need on card %#v", need)
	}
}
