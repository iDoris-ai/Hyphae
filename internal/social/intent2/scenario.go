package intent2

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Field types. Ordered enum slices run low→high. use flags: o offer, t terms, r reveal-only, q ordered, s sensitive.
type FieldType int

const (
	TInt FieldType = iota + 1
	TBool
	TText
	TEnum
	TEnumList
	TTextList
	TRange
	TGeo // geohash prefix of at most MaxText characters
)

type FieldSpec struct {
	Type                     FieldType
	Enum                     []string
	Ordered                  bool
	MaxText                  int
	Offer, Terms, RevealOnly bool
	Widest, Default          string
	Sensitive                bool
}

// Required and MustDisclose are keyed by role; "" is the symmetric scenario.
// Required keys are offer fields, or "summary"/"window"/"area"/"party".
// MustDisclose keys must have reached the peer before any accept (02 §1).
// Negotiable values: "min", "max", or "sell=min,buy=max".
type Scenario struct {
	Category, DefaultAuto, MaxAuto string
	PV, DefaultPeers               int
	Roles                          []string
	Fields                         map[string]FieldSpec
	Required, MustDisclose         map[string][]string
	AdultOnly                      bool
	Negotiable                     map[string]string
}

var disclosure = []string{"public", "r0", "r1", "r2", "r3", "r4", "confirmed"}
var autoOrder = []string{"disclose", "propose", "accept"}

func levelIndex(s string) int { return slices.Index(disclosure, s) }

func spec(t FieldType, enum, use, widest, def string, max int) FieldSpec {
	fs := FieldSpec{Type: t, Widest: widest, Default: def, MaxText: max}
	if enum != "" {
		fs.Enum = strings.Fields(enum)
	}
	fs.Offer, fs.Terms, fs.RevealOnly = strings.ContainsRune(use, 'o'), strings.ContainsRune(use, 't'), strings.ContainsRune(use, 'r')
	fs.Ordered, fs.Sensitive = strings.ContainsRune(use, 'q'), strings.ContainsRune(use, 's')
	return fs
}

// cur is not in the 02 meal/trade tables, but both examples use it; pv 1 is cny only.
func curSpec() FieldSpec { return spec(TEnum, "cny", "ot", "public", "public", 0) }

func mealSc() Scenario {
	return Scenario{Category: "meal", PV: 1, DefaultAuto: "accept", MaxAuto: "accept", DefaultPeers: 5,
		Required: map[string][]string{"": {"summary", "window", "area", "party"}}, Negotiable: map[string]string{"budget": "max"},
		Fields: map[string]FieldSpec{
			"cuisine": spec(TEnumList, "hotpot bbq sichuan cantonese japanese western noodle vegetarian other", "ot", "public", "public", 0),
			"budget":  spec(TRange, "", "ot", "public", "public", 0), "split": spec(TEnum, "aa host guest", "ot", "public", "public", 0),
			"diet": spec(TEnumList, "no_spicy vegetarian vegan halal no_pork no_alcohol allergy", "ot", "r0", "r0", 0),
			"free": spec(TRange, "", "o", "r0", "r0", 0), "time": spec(TInt, "", "t", "", "", 0),
			"venue": spec(TText, "", "t", "", "", 64), "venue_kind": spec(TEnum, "restaurant mall cafe canteen home", "t", "", "", 0),
			"party": spec(TInt, "", "t", "", "", 20), "cur": curSpec(),
		}}
}

func tradeSc() Scenario {
	return Scenario{Category: "trade", PV: 1, Roles: []string{"sell", "buy"}, DefaultAuto: "accept", MaxAuto: "accept", DefaultPeers: 5,
		MustDisclose: map[string][]string{"sell": {"cond", "defects"}}, Negotiable: map[string]string{"price": "sell=min,buy=max"},
		Required: map[string][]string{"sell": {"item", "cat", "price", "method", "cond", "defects"}, "buy": {"item", "cat", "method"}},
		Fields: map[string]FieldSpec{
			"item": spec(TText, "", "o", "public", "public", 120), "price": spec(TInt, "", "ot", "public", "public", 0),
			"cat":  spec(TEnum, "phone laptop tablet camera appliance furniture book clothing bike other", "o", "public", "public", 0),
			"nego": spec(TBool, "", "o", "public", "public", 0), "method": spec(TEnumList, "meet ship", "ot", "public", "public", 0),
			"cond": spec(TEnum, "parts fair good like_new new", "oq", "public", "r0", 0), "defects": spec(TText, "", "o", "public", "r0", 280),
			"inspect": spec(TBool, "", "ot", "public", "r0", 0), "proof": spec(TBool, "", "o", "public", "r1", 0),
			"pay_when": spec(TEnum, "on_meet on_delivery", "ot", "public", "r0", 0), "time": spec(TInt, "", "t", "", "", 0),
			"spot": spec(TText, "", "t", "r1", "", 64), "spot_kind": spec(TEnum, "metro mall cafe store other_public home", "t", "r1", "", 0),
			"contact": spec(TText, "", "r", "confirmed", "confirmed", 64), "ship_addr": spec(TText, "", "r", "confirmed", "confirmed", 120),
			"cur": curSpec(),
		}}
}

// date has no time or cur: meeting and money are outside this scenario (02 §4).
func dateSc() Scenario {
	return Scenario{Category: "date", PV: 1, AdultOnly: true, DefaultAuto: "disclose", MaxAuto: "disclose", DefaultPeers: 3,
		Required: map[string][]string{"": {"summary", "seek"}}, MustDisclose: map[string][]string{"": {"gender", "age_band"}},
		Fields: map[string]FieldSpec{
			"seek": spec(TEnum, "friend partner", "o", "public", "public", 0), "interests": spec(TTextList, "", "o", "public", "public", 16),
			"geo": spec(TGeo, "", "o", "public", "public", 4), "gender": spec(TEnum, "f m x", "o", "public", "r0", 0),
			"age_band":    spec(TEnum, "18_24 25_29 30_34 35_39 40_49 50p", "oq", "r0", "r0", 0),
			"height_band": spec(TEnum, "u160 160_169 170_179 180p", "o", "r1", "r1", 0),
			"edu":         spec(TEnum, "hs college bachelor master phd", "oq", "r1", "r1", 0),
			"job_field":   spec(TEnum, "tech finance edu medical gov art service student other", "o", "r1", "r2", 0),
			"smoke":       spec(TEnum, "no sometimes yes", "o", "r1", "r1", 0), "drink": spec(TEnum, "no sometimes yes", "o", "r1", "r1", 0),
			"marital": spec(TEnum, "single divorced widowed", "o", "r1", "r2", 0), "kids": spec(TEnum, "none has", "o", "r1", "r2", 0),
			"intro":       spec(TText, "", "o", "r1", "r2", 280),
			"seek_gender": spec(TText, "", "s", "", "", 64), "income_band": spec(TText, "", "s", "", "", 64),
			"religion": spec(TText, "", "s", "", "", 64), "health": spec(TText, "", "s", "", "", 64),
			"politics": spec(TText, "", "s", "", "", 64), "address": spec(TText, "", "s", "", "", 120),
		}}
}

// scenarios builds every dictionary, in this order (category then pv);
// TestContractShape pins it.
var scenarios = []func() Scenario{dateSc, mealSc, tradeSc}

// Supported lists the (category, pv) pairs this package has dictionaries for,
// in the order of scenarios.
func Supported() []ScenarioID {
	out := []ScenarioID{}
	for _, mk := range scenarios {
		s := mk()
		out = append(out, ScenarioID{s.Category, s.PV})
	}
	return out
}

// ScenarioID names a scenario dictionary.
type ScenarioID struct {
	Category string `json:"category"`
	PV       int    `json:"pv"`
}

// Lookup builds a fresh copy each call, so a caller cannot corrupt the dictionary.
// A published (category, pv) dictionary is frozen: replicas and Replay of
// stored logs judge messages by it, so any change to its fields, specs, enums
// or rules needs a new pv (TestPublishedDictionariesFrozen pins them).
func Lookup(category string, pv int) (*Scenario, bool) {
	for _, mk := range scenarios {
		if s := mk(); s.Category == category && s.PV == pv {
			return &s, true
		}
	}
	return nil, false
}

func (s *Scenario) CheckValue(key string, v any) error {
	sp, ok := s.Fields[key]
	if !ok {
		return fmt.Errorf("unknown field %q", key)
	}
	nv, err := NormValue(v)
	if err != nil {
		return fmt.Errorf("field %q: %w", key, err)
	}
	if !valueOK(sp, nv) {
		return fmt.Errorf("field %q: value does not match the dictionary", key)
	}
	return nil
}

// CheckAsk rejects ask keys outside the dictionary, sensitive keys, which never
// go into ask (01 §3.2), and reveal-only keys, which only the reveal message carries.
func (s *Scenario) CheckAsk(keys []string) error {
	for _, k := range keys {
		if sp, ok := s.Fields[k]; !ok || sp.Sensitive || sp.RevealOnly {
			return fmt.Errorf("ask key %q is unknown, sensitive or reveal-only", k)
		}
	}
	return nil
}

// condOK checks a need or pref op and value against the key's dictionary type (01 §2.4).
func condOK(sp FieldSpec, op string, v any) bool {
	// Free text does not take part in matching (01 §2.4), except a sensitive key, which never leaves the device.
	scalar := sp.Type == TInt || sp.Type == TBool || sp.Type == TEnum || sp.Type == TText && sp.Sensitive
	list := sp.Type == TEnumList || sp.Type == TTextList
	switch op {
	case "=", "!=":
		return scalar && valueOK(sp, v)
	case "<=", ">=":
		return (sp.Type == TInt || sp.Type == TEnum && sp.Ordered) && valueOK(sp, v)
	case "in":
		switch l := v.(type) {
		case []string:
			return scalar && allOK(sp, l)
		case []int64:
			return scalar && allOK(sp, l)
		}
		return false
	case "has":
		s, ok := v.(string)
		return list && ok && valueOK(sp, []string{s})
	case "overlap":
		return (list || sp.Type == TRange) && valueOK(sp, v)
	}
	return false
}

func allOK[T any](sp FieldSpec, xs []T) bool {
	for _, x := range xs {
		if !valueOK(sp, x) {
			return false
		}
	}
	return len(xs) > 0 && len(xs) <= MaxValueItems
}

// limitOK: window needs 0 < from < to; party 1 <= min <= max <= 20; a negotiable
// key exactly the non-negative bound its role may set (02 §3). A key without a bound is refused.
func limitOK(s *Scenario, role, k string, l Limit) bool {
	switch k {
	case "window":
		return l.Min == nil && l.Max == nil && l.From != nil && l.To != nil && 0 < *l.From && *l.From < *l.To
	case "party":
		return l.From == nil && l.To == nil && l.Min != nil && l.Max != nil && 1 <= *l.Min && *l.Min <= *l.Max && *l.Max <= 20
	}
	bound := ""
	for _, part := range strings.Split(s.Negotiable[k], ",") {
		if r, b, found := strings.Cut(part, "="); !found || r == role {
			bound = b
			if !found {
				bound = r
			}
			break
		}
	}
	set, other := l.Min, l.Max
	if bound == "max" {
		set, other = l.Max, l.Min
	}
	return bound != "" && l.From == nil && l.To == nil && other == nil && set != nil && *set >= 0
}

// mandateDefaults fills an omitted peers or auto with the scenario default.
func (s *Scenario) mandateDefaults(m *Mandate) {
	if m.Peers == 0 {
		m.Peers = s.DefaultPeers
	}
	if m.Auto == "" {
		m.Auto = s.DefaultAuto
	}
}

// boundsSet: every negotiable key has a limit (limitOK then checks it is the role's side).
func (s *Scenario) boundsSet(limits map[string]Limit) bool {
	for k := range s.Negotiable {
		if _, ok := limits[k]; !ok {
			return false
		}
	}
	return true
}

func valueOK(sp FieldSpec, v any) bool {
	switch sp.Type {
	case TInt:
		n, ok := v.(int64) // MaxText > 0 bounds an int to 1..MaxText
		return ok && n >= 0 && (sp.MaxText == 0 || 1 <= n && n <= int64(sp.MaxText))
	case TBool:
		_, ok := v.(bool)
		return ok
	case TText:
		s, ok := v.(string)
		return ok && runesBetween(s, 1, sp.MaxText)
	case TGeo:
		s, ok := v.(string)
		return ok && runesBetween(s, 1, sp.MaxText) && strings.Trim(s, geohashChars) == ""
	case TEnum:
		s, ok := v.(string)
		return ok && slices.Contains(sp.Enum, s)
	case TEnumList:
		xs, ok := v.([]string)
		return ok && eachText(xs, func(s string) bool { return slices.Contains(sp.Enum, s) })
	case TTextList:
		xs, ok := v.([]string)
		return ok && eachText(xs, func(s string) bool { return runesBetween(s, 1, sp.MaxText) })
	case TRange:
		xs, ok := v.([]int64)
		return ok && len(xs) == 2 && 0 <= xs[0] && xs[0] <= xs[1]
	default:
		return false
	}
}

func eachText(xs []string, ok func(string) bool) bool {
	if len(xs) == 0 || len(xs) > MaxValueItems {
		return false
	}
	for _, s := range xs {
		if !ok(s) {
			return false
		}
	}
	return true
}

func runesBetween(s string, min, max int) bool {
	n := utf8.RuneCountInString(s)
	return n >= min && n <= max
}

// Mandate, Limit and Gate: the record's authorization (01 §2.5), used above.
type Mandate struct {
	Auto      string           `json:"auto"`
	Limits    map[string]Limit `json:"limits"`
	Gate      Gate             `json:"gate"`
	Peers     int              `json:"peers"`
	Proposals int              `json:"proposals"`
}
type Limit struct {
	Min  *int64 `json:"min,omitempty"`
	Max  *int64 `json:"max,omitempty"`
	From *int64 `json:"from,omitempty"`
	To   *int64 `json:"to,omitempty"`
}
type Gate struct {
	Chain       bool `json:"chain"`
	MinScore    int  `json:"min_score"`
	FriendsOnly bool `json:"friends_only"`
}
