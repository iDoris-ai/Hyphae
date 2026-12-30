package intent2

import (
	"math"
	"slices"
)

// MatchResult is the outcome of the deterministic match of a record's needs
// and prefs against the peer's disclosed view (01 §3.6).
type MatchResult struct {
	Fail             []string // need keys whose op is false or outside the dictionary: decline(no_fit)
	Unknown          []string // non-sensitive need keys the peer has not given, sorted
	Ask              []string // Unknown keys (not private-tier) for the next ask (<= MaxAsk), only when roundsLeft and no Fail
	UnknownSensitive []string // sensitive or reveal-only need keys not given: never asked, listed at final confirmation, sorted
	Undecided        []string // when !roundsLeft: non-sensitive unknowns the caller must ask a human about or decline
	Score            int      // round(100 * Σ(w×hit) / Σw) over prefs whose key the peer gave; 0 when none
}

// Match evaluates every need (public and match_only) against peer and scores
// the prefs, on canonical values (NormValue). Pure: no I/O, no clock.
func Match(r *Record, sc *Scenario, peer map[string]any, roundsLeft bool) MatchResult {
	var res MatchResult
	var unknown, ask []string
	for _, n := range r.Need {
		sp, known := sc.Fields[n.K]
		v, ok := peer[n.K]
		switch {
		case known && freeText(sp): // free text does not take part in matching (01 §2.4)
		case !known: // outside the closed dictionary: the peer can never send it
			res.Fail = appendNew(res.Fail, n.K)
		case ok && !evalOp(sc, n.K, n.Op, v, n.V):
			res.Fail = appendNew(res.Fail, n.K)
		case ok:
		case sp.Sensitive || sp.RevealOnly: // never asked (01 §3.2); reveal-only comes after Confirmed
			res.UnknownSensitive = appendNew(res.UnknownSensitive, n.K)
		default: // a private-tier need stays unknown but is never asked
			unknown = appendNew(unknown, n.K)
			if n.Tier != "private" {
				ask = appendNew(ask, n.K)
			}
		}
	}
	slices.Sort(unknown)
	slices.Sort(ask)
	slices.Sort(res.UnknownSensitive)
	res.Unknown = unknown
	switch {
	case len(res.Fail) > 0: // decline(no_fit) ends it: nothing more to ask
	case roundsLeft: // ask holds at most MaxAsk keys (01 §3.2); the rest come later
		res.Ask = slices.Clone(ask[:min(len(ask), MaxAsk)])
	default:
		res.Undecided = slices.Clone(unknown)
	}
	var sumW, hitW int
	for _, p := range r.Pref {
		v, ok := peer[p.K]
		if sp := sc.Fields[p.K]; !ok || freeText(sp) {
			continue
		}
		sumW += p.W
		if evalOp(sc, p.K, p.Op, v, p.V) {
			hitW += p.W
		}
	}
	if sumW > 0 {
		res.Score = int(math.Round(100 * float64(hitW) / float64(sumW)))
	}
	return res
}

func appendNew(xs []string, k string) []string {
	if slices.Contains(xs, k) {
		return xs
	}
	return append(xs, k)
}

// evalOp evaluates one constraint op (01 §2.4) on canonical values (int and
// int64 alike). Both values must fit the dictionary: otherwise every op is
// false, != too.
func evalOp(sc *Scenario, key, op string, peer, want any) bool {
	peer, err1 := NormValue(peer)
	want, err2 := NormValue(want)
	sp, known := sc.Fields[key]
	if err1 != nil || err2 != nil || !known || !valueOK(sp, peer) || !wantOK(sp, op, want) {
		return false
	}
	switch op {
	case "=", "!=":
		return EqualValue(peer, want) == (op == "=")
	case "<=", ">=":
		a, okA := rank(sp, peer)
		b, okB := rank(sp, want)
		return okA && okB && (op == "<=" && a <= b || op == ">=" && a >= b)
	case "in":
		return member(want, peer)
	case "has":
		return member(peer, want)
	case "overlap":
		return overlapVal(sp.Type == TRange, peer, want)
	}
	return false
}

// rank orders ints by value and ordered enums by the scenario's order.
func rank(sp FieldSpec, v any) (int64, bool) {
	if n, ok := v.(int64); ok {
		return n, true
	}
	s, ok := v.(string)
	i := slices.Index(sp.Enum, s)
	return int64(i), ok && sp.Ordered && i >= 0
}

// freeText: plain text does not take part in matching (01 §2.4); sensitive and reveal-only text does.
func freeText(sp FieldSpec) bool {
	return (sp.Type == TText || sp.Type == TTextList) && !sp.Sensitive && !sp.RevealOnly
}

// wantOK: the constraint value must fit the dictionary too — each item for
// in, one item for has, the field's own shape otherwise.
func wantOK(sp FieldSpec, op string, want any) bool {
	switch op {
	case "in":
		xs, isStr := want.([]string)
		_, isInt := want.([]int64)
		return isInt && sp.Type == TInt || isStr && !slices.ContainsFunc(xs, func(e string) bool { return !valueOK(sp, e) })
	case "has":
		if s, isStr := want.(string); isStr {
			want = []string{s}
		}
	}
	return valueOK(sp, want)
}

// member reports whether v is an element of the list (canonical values).
func member(list, v any) bool {
	switch l := list.(type) {
	case []string:
		s, ok := v.(string)
		return ok && slices.Contains(l, s)
	case []int64:
		n, ok := v.(int64)
		return ok && slices.Contains(l, n)
	}
	return false
}

// overlapVal: [lo,hi] intersection for TRange fields, a shared element for
// list fields (01 §2.4). The dictionary type decides, not the list length.
func overlapVal(isRange bool, a, b any) bool {
	ra, aok := a.([]int64)
	rb, bok := b.([]int64)
	if isRange {
		return aok && bok && len(ra) == 2 && len(rb) == 2 && ra[0] <= rb[1] && rb[0] <= ra[1]
	}
	if xs, ok := a.([]string); ok {
		return slices.ContainsFunc(xs, func(x string) bool { return member(b, x) })
	}
	return aok && slices.ContainsFunc(ra, func(x int64) bool { return member(b, x) })
}
