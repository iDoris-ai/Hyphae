package intent2

import "testing"

func TestLookupAndCheckValue(t *testing.T) {
	for _, c := range []string{"meal", "trade", "date"} {
		if _, ok := Lookup(c, 1); !ok {
			t.Fatalf("%s/1 missing", c)
		}
	}
	if _, ok := Lookup("trade", 2); ok {
		t.Fatal("trade/2 must not exist")
	}
	if _, ok := Lookup("nope", 1); ok {
		t.Fatal("unknown category found")
	}
	trade, _ := Lookup("trade", 1)
	meal, _ := Lookup("meal", 1)
	date, _ := Lookup("date", 1)
	for _, c := range []struct {
		sc   *Scenario
		key  string
		v    any
		good bool
	}{
		{trade, "cond", "good", true},
		{trade, "cond", "mint", false},
		{trade, "price", int64(450000), true},
		{trade, "price", "4500", false},
		{trade, "method", []string{"meet"}, true},
		{trade, "method", []string{"teleport"}, false},
		{trade, "pay_when", "prepay", false},
		{trade, "cur", "cny", true},
		{trade, "unknown_key", "x", false},
		{meal, "budget", []int64{0, 15000}, true},
		{meal, "budget", []int64{15000, 0}, false},
		{meal, "diet", []string{"no_spicy"}, true},
		{date, "age_band", "30_34", true},
		{date, "age_band", "32", false},
	} {
		if err := c.sc.CheckValue(c.key, c.v); (err == nil) != c.good {
			t.Errorf("%s %s=%v: err=%v, want good=%v", c.sc.Category, c.key, c.v, err, c.good)
		}
	}
	if !date.AdultOnly || date.MaxAuto != "disclose" {
		t.Fatal("date must be adult-only with auto at most disclose")
	}
	for _, k := range []string{"seek_gender", "income_band", "religion", "health", "politics", "address"} {
		if !date.Fields[k].Sensitive {
			t.Errorf("date %s must be sensitive", k)
		}
	}
	for k, f := range trade.Fields {
		if k == "pay_when" {
			for _, e := range f.Enum {
				if e != "on_meet" && e != "on_delivery" {
					t.Errorf("trade pay_when has %q", e)
				}
			}
		}
	}
}

func TestScenarioFixes(t *testing.T) {
	date, _ := Lookup("date", 1)
	for _, k := range []string{"time", "cur"} {
		if _, ok := date.Fields[k]; ok {
			t.Errorf("date must not have %s", k)
		}
	}
	for _, c := range []string{"meal", "trade"} {
		sc, _ := Lookup(c, 1)
		if sp := sc.Fields["cur"]; !sp.Offer || !sp.Terms || sp.Widest != "public" {
			t.Errorf("%s cur %+v", c, sp)
		}
	}
	trade, _ := Lookup("trade", 1)
	if got := trade.MustDisclose["sell"]; len(got) != 2 || len(trade.MustDisclose["buy"]) != 0 {
		t.Fatalf("trade must-disclose %v", trade.MustDisclose)
	}
	if got := date.MustDisclose[""]; len(got) != 2 {
		t.Fatalf("date must-disclose %v", got)
	}
	// Lookup hands out a copy.
	date.Fields["income_band"] = FieldSpec{}
	if again, _ := Lookup("date", 1); !again.Fields["income_band"].Sensitive {
		t.Fatal("Lookup result aliases the catalog")
	}
	date, _ = Lookup("date", 1)
	for _, k := range []string{"seek_gender", "income_band", "religion", "health", "politics", "address"} {
		if err := date.CheckAsk([]string{"smoke", k}); err == nil {
			t.Errorf("ask %s must be refused", k)
		}
	}
	for _, k := range []string{"contact", "ship_addr", "nope"} {
		if err := trade.CheckAsk([]string{k}); err == nil {
			t.Errorf("trade ask %s must be refused", k)
		}
	}
	if err := trade.CheckAsk([]string{"cond", "defects", "inspect"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		sc   *Scenario
		key  string
		v    any
		good bool
	}{
		{date, "geo", "wtw3", true},
		{date, "geo", "aaaa", false},
		{date, "geo", "wtw3e", false},
		{trade, "price", int64(-1), false},
		{trade, "time", int64(-1), false},
	} {
		if err := c.sc.CheckValue(c.key, c.v); (err == nil) != c.good {
			t.Errorf("%s %s=%v: err=%v, want good=%v", c.sc.Category, c.key, c.v, err, c.good)
		}
	}
	meal, _ := Lookup("meal", 1)
	if err := meal.CheckValue("budget", []int64{-5, 0}); err == nil {
		t.Fatal("negative budget")
	}
}

func TestPartyTermBounds(t *testing.T) {
	meal, _ := Lookup("meal", 1)
	for v, good := range map[int64]bool{0: false, 1: true, 20: true, 21: false} {
		if err := meal.CheckValue("party", v); (err == nil) != good {
			t.Errorf("party %d: err=%v", v, err)
		}
	}
}
