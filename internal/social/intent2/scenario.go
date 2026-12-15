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

// Required keys are offer fields, or "summary"/"window"/"area"/"party". Role "" is symmetric.
// Negotiable values: "min", "max", or "sell=min,buy=max".
type Scenario struct {
	Category, DefaultAuto, MaxAuto string
	PV, DefaultPeers               int
	Roles, MustDisclose            []string
	Fields                         map[string]FieldSpec
	Required                       map[string][]string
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

func common(m map[string]FieldSpec) map[string]FieldSpec {
	if _, ok := m["cur"]; !ok {
		m["cur"] = spec(TEnum, "cny", "ot", "public", "public", 0)
	}
	if _, ok := m["time"]; !ok {
		m["time"] = spec(TInt, "", "t", "", "", 0)
	}
	return m
}

func mealSc() Scenario {
	return Scenario{Category: "meal", PV: 1, DefaultAuto: "accept", MaxAuto: "accept", DefaultPeers: 5,
		Required: map[string][]string{"": {"summary", "window", "area", "party"}}, Negotiable: map[string]string{"budget": "max"},
		Fields: common(map[string]FieldSpec{
			"cuisine": spec(TEnumList, "hotpot bbq sichuan cantonese japanese western noodle vegetarian other", "ot", "public", "public", 0),
			"budget":  spec(TRange, "", "ot", "public", "public", 0), "split": spec(TEnum, "aa host guest", "ot", "public", "public", 0),
			"diet": spec(TEnumList, "no_spicy vegetarian vegan halal no_pork no_alcohol allergy", "ot", "r0", "r0", 0),
			"free": spec(TRange, "", "o", "r0", "r0", 0), "time": spec(TInt, "", "t", "", "", 0),
			"venue": spec(TText, "", "t", "", "", 64), "venue_kind": spec(TEnum, "restaurant mall cafe canteen home", "t", "", "", 0),
			"party": spec(TInt, "", "t", "", "", 0),
		})}
}

func tradeSc() Scenario {
	return Scenario{Category: "trade", PV: 1, Roles: []string{"sell", "buy"}, DefaultAuto: "accept", MaxAuto: "accept", DefaultPeers: 5,
		MustDisclose: []string{"cond", "defects"}, Negotiable: map[string]string{"price": "sell=min,buy=max"},
		Required: map[string][]string{"sell": {"item", "cat", "price", "method", "cond", "defects"}, "buy": {"item", "cat", "method"}},
		Fields: common(map[string]FieldSpec{
			"item": spec(TText, "", "o", "public", "public", 120), "price": spec(TInt, "", "ot", "public", "public", 0),
			"cat":  spec(TEnum, "phone laptop tablet camera appliance furniture book clothing bike other", "o", "public", "public", 0),
			"nego": spec(TBool, "", "o", "public", "public", 0), "method": spec(TEnumList, "meet ship", "ot", "public", "public", 0),
			"cond": spec(TEnum, "parts fair good like_new new", "oq", "public", "r0", 0), "defects": spec(TText, "", "o", "public", "r0", 280),
			"inspect": spec(TBool, "", "ot", "public", "r0", 0), "proof": spec(TBool, "", "o", "public", "r1", 0),
			"pay_when": spec(TEnum, "on_meet on_delivery", "ot", "public", "r0", 0), "time": spec(TInt, "", "t", "", "", 0),
			"spot": spec(TText, "", "t", "r1", "", 64), "spot_kind": spec(TEnum, "metro mall cafe store other_public home", "t", "r1", "", 0),
			"contact": spec(TText, "", "r", "confirmed", "confirmed", 64), "ship_addr": spec(TText, "", "r", "confirmed", "confirmed", 120),
		})}
}

func dateSc() Scenario {
	return Scenario{Category: "date", PV: 1, AdultOnly: true, DefaultAuto: "disclose", MaxAuto: "disclose", DefaultPeers: 3,
		Required: map[string][]string{"": {"summary", "seek"}}, MustDisclose: []string{"gender", "age_band"},
		Fields: common(map[string]FieldSpec{
			"seek": spec(TEnum, "friend partner", "o", "public", "public", 0), "interests": spec(TTextList, "", "o", "public", "public", 16),
			"geo": spec(TText, "", "o", "public", "public", 4), "gender": spec(TEnum, "f m x", "o", "public", "r0", 0),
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
		})}
}

var catalog = []Scenario{mealSc(), tradeSc(), dateSc()}

func Lookup(category string, pv int) (*Scenario, bool) {
	for i := range catalog {
		if catalog[i].Category == category && catalog[i].PV == pv {
			return &catalog[i], true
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

func valueOK(sp FieldSpec, v any) bool {
	switch sp.Type {
	case TInt:
		_, ok := v.(int64)
		return ok
	case TBool:
		_, ok := v.(bool)
		return ok
	case TText:
		s, ok := v.(string)
		return ok && runesBetween(s, 1, sp.MaxText)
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
		return ok && len(xs) == 2 && xs[0] <= xs[1]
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
