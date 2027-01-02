package intent2

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// CheckTerms checks a proposal's terms, normalised first (NormValue), against
// the dictionary and the mandate (01 §3.6). err: a key that is not negotiable,
// a value that fails the dictionary, or ErrNeedFail for a term violating the
// record's own need. over: keys outside mandate.limits (or missing while
// bounded) or the record window / party, and trade method "ship" (always).
func CheckTerms(r *Record, sc *Scenario, terms map[string]any) (over []string, err error) {
	var errs []error
	valid := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(terms)) {
		sp, ok := sc.Fields[k]
		if !ok || !sp.Terms {
			errs = append(errs, fmt.Errorf("term %q is not a negotiable field of %s", k, sc.Category))
			continue
		}
		v, err := NormValue(terms[k])
		if err == nil {
			err = checkTermValue(sc, sp, k, v)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("term %q: %w", k, err))
			continue
		}
		valid[k] = v
	}
	mark := func(k string) { over = appendNew(over, k) }
	for k, v := range valid {
		if termOver(r, sc, k, v) {
			mark(k)
		}
	}
	// A bounded term that is left out is not within the bound: a price limit
	// needs a price, a window a time, a record party a party.
	bounded := map[string]bool{"time": r.Window != nil, "party": r.Party != nil}
	for k := range r.Mandate.Limits {
		if k == "window" {
			k = "time"
		}
		bounded[k] = true
	}
	for k, b := range bounded {
		if _, ok := terms[k]; b && !ok && sc.Fields[k].Terms {
			mark(k)
		}
	}
	// A term must not violate the record's own need on the same key (free
	// text excepted): a hard failure, not an over_limit a human may approve.
	for _, n := range r.Need {
		if v, ok := valid[n.K]; ok && !freeText(sc.Fields[n.K]) && !termMeets(sc, n, v) {
			errs = append(errs, fmt.Errorf("term %q: %w", n.K, ErrNeedFail))
		}
	}
	slices.Sort(over)
	return over, errors.Join(errs...)
}

// checkTermValue is CheckValue, except where a term picks one value (02):
// meal budget is a single upper bound, trade method a single enum ("meet").
func checkTermValue(sc *Scenario, sp FieldSpec, k string, v any) error {
	switch {
	case sp.Type == TRange:
		if n, ok := v.(int64); ok {
			return sc.CheckValue(k, []int64{0, n})
		}
	case sc.Category == "trade" && k == "method":
		if x, ok := v.(string); ok {
			return sc.CheckValue(k, []string{x})
		}
	default:
		return sc.CheckValue(k, v)
	}
	return errors.New("must be a single value")
}

var ErrNeedFail = errors.New("intent2: term violates the record's own need")

// termMeets evaluates a need on a term. A meal budget cap c must lie inside
// an overlap range (lo <= c <= hi) or meet <= / >=; for has / overlap a single
// enum is lifted to a list ("meet" → ["meet"]).
func termMeets(sc *Scenario, n Constraint, v any) bool {
	sp := sc.Fields[n.K]
	if c, isInt := v.(int64); isInt && sp.Type == TRange {
		w, _ := NormValue(n.V)
		rg, isRg := w.([]int64)
		b, isB := w.(int64)
		return n.Op == "overlap" && isRg && len(rg) == 2 && rg[0] <= c && c <= rg[1] ||
			n.Op == "<=" && isB && c <= b || n.Op == ">=" && isB && c >= b
	}
	if x, isStr := v.(string); isStr && sp.Type == TEnumList && (n.Op == "has" || n.Op == "overlap") {
		v = []string{x}
	}
	return evalOp(sc, n.K, n.Op, v, n.V)
}

func termOver(r *Record, sc *Scenario, key string, v any) bool {
	l, _ := r.Limit(key)
	w, _ := r.Limit("window")
	switch {
	case outside(v, l.Min, l.Max):
		return true
	case key == "time":
		return outside(v, w.From, w.To) || r.Window != nil && outside(v, &r.Window.From, &r.Window.To)
	case key == "party" && r.Party != nil:
		lo, hi := int64(r.Party.Min), int64(r.Party.Max)
		return outside(v, &lo, &hi)
	}
	// First version trades by meet only: ship terms are always over mandate.
	return sc.Category == "trade" && key == "method" && isShip(v)
}

// isShip reports whether a method value is "ship" or a list containing it.
func isShip(v any) bool { return v == "ship" || member(v, "ship") }

// outside reports whether the int v is below lo or above hi (nil: unbounded).
func outside(v any, lo, hi *int64) bool {
	n, ok := v.(int64)
	return ok && (lo != nil && n < *lo || hi != nil && n > *hi)
}

// AutoAllows: mandate.auto covers step (disclose < propose < accept; never
// confirm or reveal), capped by the scenario's MaxAuto, and with
// gate.friends_only only for a friend. gate.chain / min_score are skipped:
// the trial has no invite chain or score (03-trial-plan).
func AutoAllows(r *Record, step, relation string) bool {
	sc, ok := Lookup(r.Category, r.PV)
	ai := slices.Index(autoOrder, r.Mandate.Auto)
	si := slices.Index(autoOrder, step)
	friendOK := !r.Mandate.Gate.FriendsOnly || relation == "friend"
	return ok && friendOK && ai >= 0 && si >= 0 && ai >= si && si <= slices.Index(autoOrder, sc.MaxAuto)
}
