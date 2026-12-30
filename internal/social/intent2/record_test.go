package intent2

import (
	"slices"
	"strings"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/social"
)

const tradeJSON = `{
  "v": 1,
  "iid": "9f2c41d07a6e4b1f8c3d5e6f70812a9b",
  "category": "trade", "pv": 1, "role": "sell",
  "principal": {"key": "<self>", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "goal": "一周内卖掉 MacBook Air M2，同城面交",
  "summary": "出 MacBook Air M2 16G/512G，4500，徐汇面交",
  "approved_at": 1796700300,
  "window": {"from": 1796700000, "to": 1797304800},
  "area": "上海·徐汇", "geo": "wtw3e",
  "expires_at": 1797304800,
  "prov": {"window": "said", "area": "said"},
  "offer": {
    "item":   {"val": "MacBook Air M2 16G/512G", "tier": "public", "src": "said"},
    "cat":    {"val": "laptop", "tier": "public", "src": "said"},
    "price":  {"val": 450000, "tier": "public", "src": "said"},
    "cur":    {"val": "cny", "tier": "public", "src": "default"},
    "nego":   {"val": true, "tier": "public", "src": "said"},
    "method": {"val": ["meet"], "tier": "public", "src": "said"},
    "cond":   {"val": "good", "tier": "match_only", "reveal": "r0", "src": "confirmed"},
    "defects":{"val": "A 面有一道划痕", "tier": "match_only", "reveal": "r0", "src": "said"},
    "spot":   {"val": "徐家汇地铁站 9 号口", "tier": "match_only", "reveal": "r1", "src": "said"},
    "contact":{"val": "微信 jason_sh", "tier": "match_only", "reveal": "confirmed", "src": "said"},
    "battery":{"val": 91, "tier": "match_only", "reveal": "r1", "src": "inferred", "conf": 60}
  },
  "need": [
    {"k": "method", "op": "has", "v": "meet", "tier": "public", "src": "said"}
  ],
  "pref": [
    {"k": "pay_when", "op": "=", "v": "on_meet", "w": 3, "src": "inferred", "conf": 80}
  ],
  "mandate": {
    "auto": "accept",
    "limits": {"price": {"min": 400000}, "window": {"from": 1796700000, "to": 1797304800}},
    "gate": {"chain": true, "min_score": 0, "friends_only": false},
    "peers": 5, "proposals": 3
  }
}`

const mealJSON = `{
  "v": 1, "iid": "3b1c41d07a6e4b1f8c3d5e6f70812a9b",
  "category": "meal", "pv": 1,
  "principal": {"key": "<A>", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "summary": "周六晚徐汇火锅，找 2–3 人，人均 150 内，AA",
  "approved_at": 1797000000,
  "window": {"from": 1797069600, "to": 1797080400}, "area": "上海·徐汇", "geo": "wtw3e",
  "party": {"min": 3, "max": 4}, "expires_at": 1797066000,
  "prov": {"window": "confirmed", "area": "said", "party": "said"},
  "offer": {"cuisine": {"val": ["hotpot"], "tier": "public", "src": "said"},
            "budget": {"val": [0, 15000], "tier": "public", "src": "said"},
            "split": {"val": "aa", "tier": "public", "src": "said"}},
  "need": [], "pref": [],
  "mandate": {"auto": "accept", "limits": {"budget": {"max": 15000}, "window": {"from": 1797069600, "to": 1797080400}},
              "gate": {"chain": true}, "peers": 5, "proposals": 3}
}`

const dateJSON = `{
  "v": 1, "iid": "c71c41d07a6e4b1f8c3d5e6f70812a9b", "category": "date", "pv": 1,
  "principal": {"key": "<A>", "adult": true},
  "agent": {"name": "agent24", "ver": "0.9.2"},
  "summary": "在上海，喜欢徒步和看展，认真找对象",
  "approved_at": 1797800000,
  "area": "上海", "geo": "wtw3", "expires_at": 1797909600, "prov": {"area": "said"},
  "offer": {"seek": {"val": "partner", "tier": "public", "src": "said"},
            "interests": {"val": ["徒步", "看展"], "tier": "public", "src": "said"},
            "gender": {"val": "m", "tier": "match_only", "reveal": "r0", "src": "said"},
            "age_band": {"val": "30_34", "tier": "match_only", "reveal": "r0", "src": "said", "quote": "我 32"},
            "job_field": {"val": "tech", "tier": "match_only", "reveal": "r2", "src": "said", "quote": "做软件的"},
            "income_band": {"val": "…", "tier": "private", "src": "said"}},
  "need": [{"k": "gender", "op": "=", "v": "f", "tier": "match_only", "src": "said"},
           {"k": "age_band", "op": "in", "v": ["25_29", "30_34"], "tier": "match_only", "src": "confirmed"}],
  "pref": [{"k": "smoke", "op": "=", "v": "no", "w": 4, "src": "said"}],
  "mandate": {"auto": "disclose", "limits": {}, "gate": {"chain": true}, "peers": 3, "proposals": 0}
}`

func mustParse(t *testing.T, raw string) *Record {
	t.Helper()
	r, err := ParseRecord([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return r
}

func requireErr(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error containing %q", sub)
	}
	if !strings.Contains(err.Error(), sub) {
		t.Fatalf("error %q does not contain %q", err.Error(), sub)
	}
}

func TestExamplesValidate(t *testing.T) {
	trade := mustParse(t, tradeJSON)
	if err := trade.Validate(1797304800 - 1000); err != nil {
		t.Fatal(err)
	}
	if _, ok := trade.Offer["battery"]; !ok {
		t.Fatal("inferred battery must remain on the record")
	}
	if trade.Offer["price"].Val != int64(450000) {
		t.Fatalf("price canonical = %T %v", trade.Offer["price"].Val, trade.Offer["price"].Val)
	}
	meal := mustParse(t, mealJSON)
	if err := meal.Validate(1797066000 - 1000); err != nil {
		t.Fatal(err)
	}
	date := mustParse(t, dateJSON)
	if err := date.Validate(1797909600 - 1000); err != nil {
		t.Fatal(err)
	}
	if got := date.Need[1].V; !EqualValue(got, []string{"25_29", "30_34"}) {
		t.Fatalf("age need = %#v", got)
	}
}

func TestDictionaryShape(t *testing.T) {
	meal, ok := Lookup("meal", 1)
	if !ok || meal.MaxAuto != "accept" || meal.DefaultPeers != 5 || meal.Negotiable["budget"] != "max" {
		t.Fatalf("meal profile %+v", meal)
	}
	if meal.Fields["diet"].Widest != "r0" || meal.Fields["cur"].Enum[0] != "cny" {
		t.Fatal("meal dictionary")
	}
	trade, ok := Lookup("trade", 1)
	if !ok {
		t.Fatal("trade")
	}
	if join := strings.Join(trade.Fields["cond"].Enum, ","); join != "parts,fair,good,like_new,new" || !trade.Fields["cond"].Ordered {
		t.Fatalf("cond order %s", join)
	}
	if trade.Negotiable["price"] != "sell=min,buy=max" || !slices.Contains(trade.MustDisclose["sell"], "defects") || len(trade.MustDisclose["buy"]) != 0 {
		t.Fatal("trade negotiable")
	}
	if trade.Fields["ship_addr"].RevealOnly && trade.Fields["ship_addr"].Sensitive {
		t.Fatal("ship_addr is reveal-at-confirmed; sensitive flag would block it")
	}
	date, ok := Lookup("date", 1)
	if !ok || !date.AdultOnly || date.MaxAuto != "disclose" || date.DefaultPeers != 3 {
		t.Fatal("date profile")
	}
	for _, k := range []string{"seek_gender", "income_band", "religion", "health", "politics", "address"} {
		sp := date.Fields[k]
		if !sp.Sensitive || sp.Offer || sp.RevealOnly {
			t.Fatalf("%s flags %+v", k, sp)
		}
	}
	if date.Fields["geo"].MaxText != 4 || date.Fields["age_band"].Widest != "r0" || !date.Fields["edu"].Ordered {
		t.Fatal("date fields")
	}
	if _, ok := Lookup("trade", 2); ok {
		t.Fatal("unknown pv")
	}
	if err := meal.CheckValue("budget", []int64{15000, 0}); err == nil {
		t.Fatal("range")
	}
	if err := meal.CheckValue("venue", strings.Repeat("店", 65)); err == nil {
		t.Fatal("venue length")
	}
	if err := meal.CheckValue("split", "free"); err == nil {
		t.Fatal("enum")
	}
	if err := trade.CheckValue("method", []string{"meet"}); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRules(t *testing.T) {
	now := int64(1797304800 - 1000)
	base := func() *Record { return mustParse(t, tradeJSON) }

	r := base()
	r.Category = "nope"
	requireErr(t, r.Validate(now), "unknown scenario")

	r = base()
	r.Role = "host"
	requireErr(t, r.Validate(now), "role")

	r = base()
	delete(r.Offer, "defects")
	requireErr(t, r.Validate(now), "required offer defects")

	r = base()
	fd := r.Offer["cond"]
	fd.Src = "default"
	r.Offer["cond"] = fd
	requireErr(t, r.Validate(now), "required offer cond")

	r = base()
	r.Offer["color"] = FieldDesc{Val: "red", Tier: "public", Src: "said"}
	requireErr(t, r.Validate(now), "not in the dictionary")

	r = base()
	fd = r.Offer["cond"]
	fd.Val = "mint"
	r.Offer["cond"] = fd
	requireErr(t, r.Validate(now), "does not match")

	r = base()
	fd = r.Offer["defects"]
	fd.Val = strings.Repeat("划", 281)
	r.Offer["defects"] = fd
	requireErr(t, r.Validate(now), "does not match")

	r = base()
	fd = r.Offer["item"]
	fd.Tier = "secret"
	r.Offer["item"] = fd
	requireErr(t, r.Validate(now), "tier")

	r = base()
	fd = r.Offer["item"]
	fd.Reveal = "r0"
	r.Offer["item"] = fd
	requireErr(t, r.Validate(now), "reveal")

	r = base()
	fd = r.Offer["contact"]
	fd.Tier = "private"
	fd.Reveal = "confirmed"
	r.Offer["contact"] = fd
	requireErr(t, r.Validate(now), "reveal")

	r = base()
	fd = r.Offer["contact"]
	fd.Reveal = "r1"
	r.Offer["contact"] = fd
	requireErr(t, r.Validate(now), "wider")

	r = base()
	fd = r.Offer["spot"]
	fd.Tier = "public"
	fd.Reveal = ""
	r.Offer["spot"] = fd
	requireErr(t, r.Validate(now), "wider")

	r = base()
	fd = r.Offer["battery"]
	fd.Conf = nil
	r.Offer["battery"] = fd
	requireErr(t, r.Validate(now), "conf 0..100")

	r = base()
	c := 101
	fd = r.Offer["battery"]
	fd.Conf = &c
	r.Offer["battery"] = fd
	requireErr(t, r.Validate(now), "conf 0..100")

	r = base()
	c = 0
	fd = r.Offer["battery"]
	fd.Conf = &c
	r.Offer["battery"] = fd
	if err := r.Validate(now); err != nil {
		t.Fatal(err)
	}

	r = base()
	c = 10
	fd = r.Offer["item"]
	fd.Conf = &c
	r.Offer["item"] = fd
	requireErr(t, r.Validate(now), "conf is only allowed")

	r = base()
	r.Need[0].Src = "inferred"
	requireErr(t, r.Validate(now), "need 0")

	r = base()
	r.Prov["window"] = "inferred"
	requireErr(t, r.Validate(now), "prov.window")

	r = base()
	delete(r.Prov, "area")
	requireErr(t, r.Validate(now), "prov.area")

	r = base()
	r.Mandate.Proposals = 4
	requireErr(t, r.Validate(now), "proposals")

	r = base()
	r.Mandate.Peers = 0
	requireErr(t, r.Validate(now), "peers")

	r = base()
	r.Summary = ""
	requireErr(t, r.Validate(now), "summary")

	r = base()
	r.Summary = strings.Repeat("字", 281)
	requireErr(t, r.Validate(now), "summary")

	r = base()
	r.ExpiresAt = now
	requireErr(t, r.Validate(now), "expires_at")

	r = base()
	r.ExpiresAt = now + 30*24*60*60 + 1
	requireErr(t, r.Validate(now), "expires_at")

	r = base()
	r.Geo = "wtw3ee"
	requireErr(t, r.Validate(now), "geo")

	r = base()
	r.ApprovedAt = 0
	requireErr(t, r.Validate(now), "approved_at")

	r = base()
	r.Window.From = r.Window.To
	requireErr(t, r.Validate(now), "window")

	r = base()
	r.V = 2
	requireErr(t, r.Validate(now), "v must be 1")

	r = base()
	r.IID = "abc"
	requireErr(t, r.Validate(now), "iid")

	r = base()
	r.Pref[0].W = 0
	requireErr(t, r.Validate(now), "weight")

	// Buy does not need price, cond or defects. Window is optional.
	r = base()
	r.Role = "buy"
	delete(r.Offer, "price")
	delete(r.Offer, "cond")
	delete(r.Offer, "defects")
	r.Window = nil
	delete(r.Prov, "window")
	max := int64(430000)
	r.Mandate.Limits = map[string]Limit{"price": {Max: &max}}
	if err := r.Validate(now); err != nil {
		t.Fatal(err)
	}

	date := mustParse(t, dateJSON)
	dnow := int64(1797909600 - 1000)
	date.Mandate.Auto = "accept"
	requireErr(t, date.Validate(dnow), "mandate.auto")

	date = mustParse(t, dateJSON)
	date.Principal.Adult = false
	requireErr(t, date.Validate(dnow), "adult")

	date = mustParse(t, dateJSON)
	date.Geo = "wtw3e"
	requireErr(t, date.Validate(dnow), "geo")

	date = mustParse(t, dateJSON)
	fd = date.Offer["income_band"]
	fd.Tier = "match_only"
	fd.Reveal = "r0"
	date.Offer["income_band"] = fd
	requireErr(t, date.Validate(dnow), "sensitive")

	date = mustParse(t, dateJSON)
	fd = date.Offer["income_band"]
	fd.Tier = "public"
	date.Offer["income_band"] = fd
	requireErr(t, date.Validate(dnow), "sensitive")

	date = mustParse(t, dateJSON)
	fd = date.Offer["income_band"]
	fd.Tier = "match_only"
	fd.Reveal = ""
	date.Offer["income_band"] = fd
	if err := date.Validate(dnow); err != nil {
		t.Fatal(err)
	}

	meal := mustParse(t, mealJSON)
	mnow := int64(1797066000 - 1000)
	meal.Party.Max = 21
	requireErr(t, meal.Validate(mnow), "party")

	meal = mustParse(t, mealJSON)
	meal.Role = "sell"
	requireErr(t, meal.Validate(mnow), "role")

	meal = mustParse(t, mealJSON)
	delete(meal.Offer, "budget")
	meal.Offer["budget"] = FieldDesc{Val: []int64{15000, 0}, Tier: "public", Src: "said"}
	requireErr(t, meal.Validate(mnow), "does not match")

	meal = mustParse(t, mealJSON)
	meal.Offer["diet"] = FieldDesc{Val: []string{"no_spicy"}, Tier: "public", Src: "said"}
	requireErr(t, meal.Validate(mnow), "wider")

	// Two problems come back together.
	meal = mustParse(t, mealJSON)
	meal.Summary = ""
	meal.ApprovedAt = 0
	err := meal.Validate(mnow)
	requireErr(t, err, "summary")
	requireErr(t, err, "approved_at")
}

func TestParseRejects(t *testing.T) {
	bad := strings.Replace(tradeJSON, `"pv": 1`, `"pv": 1, "extra": 1`, 1)
	if _, err := ParseRecord([]byte(bad)); err == nil {
		t.Fatal("unknown field")
	}
	bad = strings.Replace(tradeJSON, `"val": 450000`, `"val": 450000.5`, 1)
	if _, err := ParseRecord([]byte(bad)); err == nil {
		t.Fatal("fraction")
	}
	bad = strings.Replace(tradeJSON, `"adult": true`, `"adult": null`, 1)
	if _, err := ParseRecord([]byte(bad)); err == nil {
		t.Fatal("null")
	}
}

// A record must not carry what its projection would leak or what peers reject.
func TestValidateNeedsAndLeaks(t *testing.T) {
	now := int64(1797304800 - 1000)
	dnow := int64(1797909600 - 1000)
	mnow := int64(1797066000 - 1000)
	trade := func() *Record { return mustParse(t, tradeJSON) }
	date := func() *Record { return mustParse(t, dateJSON) }
	meal := func() *Record { return mustParse(t, mealJSON) }
	for name, c := range map[string]struct {
		r   *Record
		now int64
		n   Constraint
		sub string
	}{
		"public sensitive need": {date(), dnow, Constraint{K: "income_band", Op: "=", V: "high", Tier: "public", Src: "said"}, "public constraint"},
		"public seek_gender":    {date(), dnow, Constraint{K: "seek_gender", Op: "=", V: "f", Tier: "public", Src: "said"}, "public constraint"},
		"public contact need":   {trade(), now, Constraint{K: "contact", Op: "=", V: "微信 x", Tier: "public", Src: "said"}, "public constraint"},
		"public ship_addr need": {trade(), now, Constraint{K: "ship_addr", Op: "=", V: "x 路 1 号", Tier: "public", Src: "said"}, "public constraint"},
		"public r0 field need":  {date(), dnow, Constraint{K: "age_band", Op: "in", V: []string{"25_29"}, Tier: "public", Src: "said"}, "public constraint"},
		"public terms-only":     {meal(), mnow, Constraint{K: "venue_kind", Op: "!=", V: "home", Tier: "public", Src: "said"}, "public constraint"},
		"unknown key":           {trade(), now, Constraint{K: "wechat", Op: "=", V: "x", Tier: "match_only", Src: "said"}, "does not fit"},
		"bad op":                {trade(), now, Constraint{K: "price", Op: ">>", V: int64(1), Tier: "public", Src: "said"}, "does not fit"},
		"in scalar":             {trade(), now, Constraint{K: "price", Op: "in", V: int64(1), Tier: "public", Src: "said"}, "does not fit"},
		"has on scalar field":   {trade(), now, Constraint{K: "cat", Op: "has", V: "laptop", Tier: "public", Src: "said"}, "does not fit"},
		"<= unordered":          {trade(), now, Constraint{K: "cat", Op: "<=", V: "laptop", Tier: "public", Src: "said"}, "does not fit"},
		"bad enum":              {trade(), now, Constraint{K: "method", Op: "has", V: "teleport", Tier: "public", Src: "said"}, "does not fit"},
		"private tier":          {trade(), now, Constraint{K: "price", Op: "<=", V: int64(1), Tier: "private", Src: "said"}, "tier"},
	} {
		c.r.Need = append(c.r.Need, c.n)
		err := c.r.Validate(c.now)
		if err == nil || !strings.Contains(err.Error(), c.sub) {
			t.Errorf("%s: err=%v, want %q", name, err, c.sub)
		}
	}
	// Local sensitive constraints, ordered enums and default-sourced needs are fine.
	d := date()
	d.Need = append(d.Need, Constraint{K: "religion", Op: "=", V: "x", Tier: "match_only", Src: "said"},
		Constraint{K: "edu", Op: ">=", V: "bachelor", Tier: "match_only", Src: "default"})
	if err := d.Validate(dnow); err != nil {
		t.Fatal(err)
	}
	r := trade()
	r.Pref = append(r.Pref, Pref{K: "nope", Op: "=", V: "x", W: 1, Src: "said"})
	requireErr(t, r.Validate(now), "pref 1")

	// Offers: terms-only fields are never public; inferred is never public.
	m := meal()
	m.Offer["venue"] = FieldDesc{Val: "我家 3 号楼", Tier: "public", Src: "said"}
	requireErr(t, m.Validate(mnow), "offer venue: wider")
	r = trade()
	c := 50
	r.Offer["proof"] = FieldDesc{Val: true, Tier: "public", Src: "inferred", Conf: &c}
	requireErr(t, r.Validate(now), "inferred cannot be public")

	// Must-disclose: seller cond with a tier that never reaches the peer before accept.
	r = trade()
	fd := r.Offer["cond"]
	fd.Reveal = "confirmed"
	r.Offer["cond"] = fd
	requireErr(t, r.Validate(now), "must-disclose cond")
	d = date()
	delete(d.Offer, "gender")
	requireErr(t, d.Validate(dnow), "must-disclose gender")
	d = date()
	fd = d.Offer["age_band"]
	fd.Src = "default"
	d.Offer["age_band"] = fd
	requireErr(t, d.Validate(dnow), "must-disclose age_band")

	// Limits follow the role's bound.
	r = trade()
	r.Mandate.Limits["price"] = Limit{Max: r.Mandate.Limits["price"].Min}
	requireErr(t, r.Validate(now), "limits.price")
	r = trade()
	r.Mandate.Limits["color"] = Limit{}
	requireErr(t, r.Validate(now), "limits.color")
	r = trade()
	from := int64(5)
	r.Mandate.Limits["window"] = Limit{From: &from, To: &from}
	requireErr(t, r.Validate(now), "limits.window")

	// Card-level fields peers would reject.
	r = trade()
	r.Geo = "aaaa"
	requireErr(t, r.Validate(now), "geo")
	r = trade()
	r.Window.To = now + 61*24*60*60
	requireErr(t, r.Validate(now), "window")
	r = trade()
	r.Summary = "   "
	requireErr(t, r.Validate(now), "summary")
	r = trade()
	r.ApprovedAt = now + social.MaxClockSkew + 1
	requireErr(t, r.Validate(now), "approved_at")
	r = trade()
	r.ApprovedAt = now + social.MaxClockSkew
	if err := r.Validate(now); err != nil {
		t.Fatal(err)
	}
	r = trade()
	r.Prov["geo"] = "said"
	requireErr(t, r.Validate(now), "prov.geo")
}

func TestParseRecordDefaults(t *testing.T) {
	r := mustParse(t, strings.Replace(dateJSON, `"gate": {"chain": true}`, `"gate": {}`, 1))
	if !r.Mandate.Gate.Chain {
		t.Fatal("gate.chain must default to true")
	}
	r = mustParse(t, strings.Replace(dateJSON, `"gate": {"chain": true}`, `"gate": {"chain": false}`, 1))
	if r.Mandate.Gate.Chain {
		t.Fatal("explicit gate.chain false must stay false")
	}
	bad := strings.Replace(tradeJSON, `"val": 450000`, `"val": 450000.5`, 1)
	if r, err := ParseRecord([]byte(bad)); err == nil || r != nil {
		t.Fatalf("partial record returned: %v %v", r, err)
	}
}

func TestValidateRound2(t *testing.T) {
	now := int64(1797304800 - 1000)
	mnow := int64(1797066000 - 1000)
	// Free text is never a constraint; a sensitive text key still is (locally).
	for _, n := range []Constraint{
		{K: "defects", Op: "=", V: "无", Tier: "public", Src: "said"},
		{K: "item", Op: "in", V: []string{"MacBook"}, Tier: "match_only", Src: "said"},
	} {
		r := mustParse(t, tradeJSON)
		r.Need = append(r.Need, n)
		requireErr(t, r.Validate(now), "does not fit")
	}
	r := mustParse(t, tradeJSON)
	var many []int64
	for i := int64(0); i < MaxValueItems+1; i++ {
		many = append(many, i)
	}
	r.Need = append(r.Need, Constraint{K: "price", Op: "in", V: many, Tier: "match_only", Src: "said"})
	requireErr(t, r.Validate(now), "does not fit")

	// Terms-only fields without a widest level never go on the ladder.
	m := mustParse(t, mealJSON)
	m.Offer["venue"] = FieldDesc{Val: "我家 3 号楼", Tier: "match_only", Reveal: "r0", Src: "said"}
	requireErr(t, m.Validate(mnow), "offer venue: wider")
	m = mustParse(t, mealJSON)
	m.Offer["venue"] = FieldDesc{Val: "我家 3 号楼", Tier: "match_only", Src: "said"}
	if err := m.Validate(mnow); err != nil {
		t.Fatal(err)
	}

	// Limits: the role's bound must be set and non-negative; window and party complete and in range.
	neg, zero, ten, big := int64(-1), int64(0), int64(10), int64(21)
	for name, l := range map[string]map[string]Limit{
		"negative floor": {"price": {Min: &neg}},
		"empty price":    {"price": {}},
		"half window":    {"window": {From: &ten}},
		"zero window":    {"window": {From: &zero, To: &ten}},
		"party zero":     {"party": {Min: &zero, Max: &ten}},
		"party big":      {"party": {Min: &ten, Max: &big}},
		"party empty":    {"party": {}},
	} {
		r := mustParse(t, tradeJSON)
		r.Mandate.Limits = l
		if err := r.Validate(now); err == nil || !strings.Contains(err.Error(), "mandate.limits") {
			t.Errorf("%s: err=%v", name, err)
		}
	}
}

func TestValidateRound4(t *testing.T) {
	now := int64(1797304800 - 1000)
	// A public need is said or confirmed; default only on a local need.
	r := mustParse(t, tradeJSON)
	r.Need = append(r.Need, Constraint{K: "inspect", Op: "=", V: true, Tier: "public", Src: "default"})
	requireErr(t, r.Validate(now), "need 1: src")
	r = mustParse(t, tradeJSON)
	r.Need = append(r.Need, Constraint{K: "inspect", Op: "=", V: true, Tier: "match_only", Src: "default"})
	if err := r.Validate(now); err != nil {
		t.Fatal(err)
	}
	// auto propose/accept needs the role's negotiable bound; disclose does not.
	r = mustParse(t, tradeJSON)
	delete(r.Mandate.Limits, "price")
	requireErr(t, r.Validate(now), "negotiable bounds")
	r.Mandate.Auto = "propose"
	requireErr(t, r.Validate(now), "negotiable bounds")
	r.Mandate.Auto = "disclose"
	if err := r.Validate(now); err != nil {
		t.Fatal(err)
	}
	m := mustParse(t, mealJSON)
	delete(m.Mandate.Limits, "budget")
	requireErr(t, m.Validate(1797066000-1000), "negotiable bounds")

	// Omitted mandate values get the scenario defaults; explicit values stay.
	raw := strings.Replace(dateJSON, `"mandate": {"auto": "disclose", "limits": {}, "gate": {"chain": true}, "peers": 3, "proposals": 0}`,
		`"mandate": {"limits": {}, "gate": {}}`, 1)
	d := mustParse(t, raw)
	if d.Mandate.Auto != "disclose" || d.Mandate.Peers != 3 || d.Mandate.Proposals != 3 || !d.Mandate.Gate.Chain {
		t.Fatalf("defaults %+v", d.Mandate)
	}
	if err := d.Validate(1797909600 - 1000); err != nil {
		t.Fatal(err)
	}
	if d = mustParse(t, dateJSON); d.Mandate.Proposals != 0 {
		t.Fatal("explicit proposals 0 must stay")
	}
}
