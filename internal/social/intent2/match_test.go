package intent2

import (
	"slices"
	"testing"
)

func i64p(v int64) *int64 { return &v }

// sellerRecord: 01 §2.1 seller example (price 4500, min 4000, meet only).
func sellerRecord() *Record {
	return &Record{
		V: 1, IID: "9f2c41d07a6e4b1f8c3d5e6f70812a9b", Category: "trade", PV: 1, Role: "sell",
		Summary: "出 MacBook Air M2 16G/512G，4500，徐汇面交", ExpiresAt: t0 + 30*24*3600,
		Offer: map[string]FieldDesc{
			"item":    {Val: "MacBook Air M2 16G/512G", Tier: "public", Src: "said"},
			"price":   {Val: int64(450000), Tier: "public", Src: "said"},
			"cur":     {Val: "cny", Tier: "public", Src: "default"},
			"method":  {Val: []string{"meet"}, Tier: "public", Src: "said"},
			"cond":    {Val: "good", Tier: "match_only", Reveal: "r0", Src: "confirmed"},
			"defects": {Val: "A 面有一道划痕", Tier: "match_only", Reveal: "r0", Src: "said"},
			"spot":    {Val: "徐家汇地铁站 9 号口", Tier: "match_only", Reveal: "r1", Src: "said"},
			"contact": {Val: "微信 jason_sh", Tier: "match_only", Reveal: "confirmed", Src: "said"},
		},
		Need: []Constraint{{K: "method", Op: "has", V: "meet", Tier: "public", Src: "said"}},
		Pref: []Pref{{K: "pay_when", Op: "=", V: "on_meet", W: 3, Src: "inferred"}},
		Mandate: Mandate{Auto: "accept",
			Limits: map[string]Limit{"price": {Min: i64p(400000)}, "window": {From: i64p(t0), To: i64p(t0 + 7*24*3600)}}},
	}
}

// buyerRecord: 02 §3 buyer example (max 4300, meet + inspect needs).
func buyerRecord() *Record {
	return &Record{
		V: 1, IID: "1f2c41d07a6e4b1f8c3d5e6f70812a9b", Category: "trade", PV: 1, Role: "buy",
		Summary: "求购 MacBook Air M2，最多 4300，面交验机", ExpiresAt: t0 + 30*24*3600,
		Offer: map[string]FieldDesc{
			"item":   {Val: "MacBook Air M2 16G", Tier: "public", Src: "said"},
			"method": {Val: []string{"meet"}, Tier: "public", Src: "said"},
		},
		Need: []Constraint{
			{K: "method", Op: "has", V: "meet", Tier: "said", Src: "said"},
			{K: "inspect", Op: "=", V: true, Tier: "said", Src: "said"},
		},
		Pref:    []Pref{{K: "pay_when", Op: "=", V: "on_meet", W: 3, Src: "said"}},
		Mandate: Mandate{Auto: "accept", Limits: map[string]Limit{"price": {Max: i64p(430000)}}},
	}
}

func dateRecord() *Record {
	return &Record{
		V: 1, IID: "2f2c41d07a6e4b1f8c3d5e6f70812a9b", Category: "date", PV: 1,
		Summary: "在上海，喜欢徒步和看展，认真找对象", ExpiresAt: t0 + 30*24*3600,
		Offer: map[string]FieldDesc{
			"seek":     {Val: "partner", Tier: "public", Src: "said"},
			"gender":   {Val: "m", Tier: "match_only", Reveal: "r0", Src: "said"},
			"age_band": {Val: "30_34", Tier: "match_only", Reveal: "r0", Src: "said"},
		},
		Need: []Constraint{
			{K: "gender", Op: "=", V: "f", Tier: "match_only", Src: "said"},
			{K: "age_band", Op: "in", V: []string{"25_29", "30_34"}, Tier: "match_only", Src: "confirmed"},
			{K: "seek_gender", Op: "=", V: "m", Tier: "match_only", Src: "said"},
		},
		Pref:    []Pref{{K: "smoke", Op: "=", V: "no", W: 4, Src: "said"}},
		Mandate: Mandate{Auto: "disclose"},
	}
}

func TestMatchNeeds(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	date, _ := Lookup("date", 1)

	// Buyer's needs against the seller's disclosed view: all true, pref hits.
	m := Match(buyerRecord(), trade, map[string]any{
		"method": []string{"meet"}, "inspect": true, "pay_when": "on_meet",
	}, true)
	if len(m.Fail) != 0 || len(m.Unknown) != 0 || len(m.UnknownSensitive) != 0 || m.Score != 100 {
		t.Fatalf("buyer vs seller: %+v", m)
	}

	// Seller's need against a ship-only peer: fail, no ask (it was given).
	m = Match(sellerRecord(), trade, map[string]any{"method": []string{"ship"}}, true)
	if !slices.Equal(m.Fail, []string{"method"}) || len(m.Ask) != 0 {
		t.Fatalf("seller vs ship: %+v", m)
	}

	// Unknown non-sensitive key: goes to Ask while rounds left, Undecided after.
	m = Match(buyerRecord(), trade, map[string]any{"method": []string{"meet"}}, true)
	if !slices.Equal(m.Unknown, []string{"inspect"}) || !slices.Equal(m.Ask, []string{"inspect"}) || len(m.Undecided) != 0 {
		t.Fatalf("ask: %+v", m)
	}
	m = Match(buyerRecord(), trade, map[string]any{"method": []string{"meet"}}, false)
	if !slices.Equal(m.Undecided, []string{"inspect"}) || len(m.Ask) != 0 {
		t.Fatalf("undecided: %+v", m)
	}

	// Sensitive need keys are never asked, even with rounds left.
	m = Match(dateRecord(), date, map[string]any{"gender": "f", "age_band": "25_29"}, true)
	if len(m.Fail) != 0 || !slices.Equal(m.UnknownSensitive, []string{"seek_gender"}) || len(m.Ask) != 0 {
		t.Fatalf("date sensitive: %+v", m)
	}

	// Ordered enum comparison via scenario order: age_band 25_29 in list hits;
	// a peer band outside the list fails.
	m = Match(dateRecord(), date, map[string]any{"gender": "f", "age_band": "40_49", "seek_gender": "m"}, true)
	if !slices.Equal(m.Fail, []string{"age_band"}) {
		t.Fatalf("date enum: %+v", m)
	}

	// Score only counts prefs whose key the peer gave.
	m = Match(dateRecord(), date, map[string]any{"gender": "f", "age_band": "30_34", "seek_gender": "m", "smoke": "yes"}, true)
	if m.Score != 0 {
		t.Fatalf("score with smoke=yes (w=4, miss): %+v", m)
	}
	m = Match(dateRecord(), date, map[string]any{"gender": "f", "age_band": "30_34", "seek_gender": "m"}, true)
	if m.Score != 0 {
		t.Fatalf("score with no pref keys given must be 0: %+v", m)
	}
}

func TestMatchOps(t *testing.T) {
	trade, _ := Lookup("trade", 1)
	// cond is ordered parts < fair < good < like_new < new.
	r := &Record{Category: "trade", PV: 1, Role: "sell", Need: []Constraint{
		{K: "cond", Op: ">=", V: "good", Tier: "match_only", Src: "said"},
		{K: "price", Op: "<=", V: int64(500000), Tier: "match_only", Src: "said"},
		{K: "free", Op: "overlap", V: []int64{100, 200}, Tier: "match_only", Src: "said"},
		{K: "pay_when", Op: "!=", V: "on_delivery", Tier: "match_only", Src: "said"},
	}}
	peer := map[string]any{
		"cond": "like_new", "price": int64(500000), "free": []int64{150, 300}, "pay_when": "on_meet",
	}
	if m := Match(r, trade, peer, true); len(m.Fail) != 0 {
		t.Fatalf("all ops should pass: %+v", m)
	}
	peer["cond"] = "fair"
	peer["price"] = int64(500001)
	peer["free"] = []int64{201, 300}
	peer["pay_when"] = "on_delivery"
	m := Match(r, trade, peer, true)
	if !slices.Equal(m.Fail, []string{"cond", "price", "free", "pay_when"}) { // record order
		t.Fatalf("want 4 fails, got %+v", m)
	}
	// array overlap
	r2 := &Record{Category: "trade", PV: 1, Need: []Constraint{
		{K: "method", Op: "overlap", V: []string{"ship"}, Tier: "match_only", Src: "said"}}}
	if m := Match(r2, trade, map[string]any{"method": []string{"meet", "ship"}}, true); len(m.Fail) != 0 {
		t.Fatalf("array overlap should hit: %+v", m)
	}
}
