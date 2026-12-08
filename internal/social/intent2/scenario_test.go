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
