package intent2

import (
	"errors"
	"fmt"
	"slices"
)

// CheckTerms validates a proposal's terms against the scenario dictionary and
// the record's mandate (01 §3.6 second check). It returns err for any key that
// is not a negotiable scenario field or whose value fails CheckValue; over
// lists the valid keys that fall outside mandate.limits, the record window /
// party, the record's own need constraints, or — for trade — method "ship",
// which is always over_limit.
func CheckTerms(r *Record, sc *Scenario, terms map[string]any) (over []string, err error) {
	var errs []error
	valid := map[string]any{}
	for k, v := range terms {
		sp, ok := sc.Fields[k]
		if !ok || !sp.Terms {
			errs = append(errs, fmt.Errorf("term %q is not a negotiable field of %s", k, sc.Category))
			continue
		}
		if err := checkTermValue(sc, sp, k, v); err != nil {
			errs = append(errs, err)
			continue
		}
		valid[k] = v
	}
	seen := map[string]bool{}
	mark := func(k string) {
		if !seen[k] {
			seen[k] = true
			over = append(over, k)
		}
	}
	for k, v := range valid {
		if termOver(r, sc, k, v) {
			mark(k)
		}
	}
	// A term must not violate the record's own need on the same key.
	for _, n := range r.Need {
		if v, ok := valid[n.K]; ok && !evalOp(sc, n.K, n.Op, v, n.V) {
			mark(n.K)
		}
	}
	slices.Sort(over)
	return over, errors.Join(errs...)
}

// checkTermValue is CheckValue, except that a term picks one value where the
// offer field lists several: a single enum for an enum list (method "meet")
// and a single upper bound for a range (meal budget).
func checkTermValue(sc *Scenario, sp FieldSpec, k string, v any) error {
	switch x := v.(type) {
	case string:
		if sp.Type == TEnumList {
			return sc.CheckValue(k, []string{x})
		}
	case int64:
		if sp.Type == TRange {
			return sc.CheckValue(k, []int64{0, x})
		}
	}
	return sc.CheckValue(k, v)
}

func termOver(r *Record, sc *Scenario, key string, v any) bool {
	if l, ok := r.Limit(key); ok {
		switch n := v.(type) {
		case int64:
			if l.Min != nil && n < *l.Min || l.Max != nil && n > *l.Max {
				return true
			}
		case []int64: // a [lo,hi] range term is bounded by its endpoints
			if len(n) == 2 && (l.Min != nil && n[0] < *l.Min || l.Max != nil && n[1] > *l.Max) {
				return true
			}
		}
	}
	if key == "time" {
		n, ok := v.(int64)
		if !ok {
			return false
		}
		if l, ok := r.Limit("window"); ok {
			if l.From != nil && n < *l.From || l.To != nil && n > *l.To {
				return true
			}
		}
		if r.Window != nil && (n < r.Window.From || n > r.Window.To) {
			return true
		}
	}
	if key == "party" {
		n, ok := v.(int64)
		return ok && r.Party != nil && (n < int64(r.Party.Min) || n > int64(r.Party.Max))
	}
	// First version trades by meet only: ship terms are always over mandate.
	if sc.Category == "trade" && key == "method" && isShip(v) {
		return true
	}
	return false
}

// isShip reports whether a method term value is "ship", as a single string or
// inside a list (the dictionary types method as a list; doc examples show both).
func isShip(v any) bool {
	if v == "ship" {
		return true
	}
	if xs, ok := v.([]string); ok {
		return slices.Contains(xs, "ship")
	}
	return false
}

// AutoAllows reports whether the record's mandate.auto covers step. The order
// is disclose < propose < accept; confirm and reveal are never automatic.
func AutoAllows(r *Record, step string) bool {
	ai := slices.Index(autoOrder, r.Mandate.Auto)
	si := slices.Index(autoOrder, step)
	return ai >= 0 && si >= 0 && ai >= si
}
