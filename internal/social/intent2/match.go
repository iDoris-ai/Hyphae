package intent2

import (
	"math"
	"slices"
)

// MatchResult is the outcome of the deterministic match of a record's needs
// and prefs against the peer's disclosed view (01 §3.6).
type MatchResult struct {
	Fail             []string // need keys whose op evaluated false: decline(no_fit)
	Unknown          []string // non-sensitive need keys the peer has not given, sorted
	Ask              []string // unknown non-sensitive keys for the next ask (<= MaxAsk), only when roundsLeft
	UnknownSensitive []string // sensitive need keys the peer has not given: never asked, listed at final confirmation
	Undecided        []string // when !roundsLeft: non-sensitive unknowns the caller must ask a human about or decline
	Score            int      // round(100 * Σ(w×hit) / Σw) over prefs whose key the peer gave; 0 when none
}

// Match evaluates every need (public and match_only) against peer and scores
// the prefs. peer holds canonical values (int64, bool, string, []string,
// []int64). Pure: no I/O, no clock.
func Match(r *Record, sc *Scenario, peer map[string]any, roundsLeft bool) MatchResult {
	var res MatchResult
	var unknown []string
	for _, n := range r.Need {
		v, ok := peer[n.K]
		if !ok {
			if needSensitive(sc, n.K) {
				res.UnknownSensitive = append(res.UnknownSensitive, n.K)
			} else {
				unknown = append(unknown, n.K)
			}
			continue
		}
		if !evalOp(sc, n.K, n.Op, v, n.V) {
			res.Fail = append(res.Fail, n.K)
		}
	}
	slices.Sort(unknown)
	res.Unknown = unknown
	if roundsLeft {
		res.Ask = slices.Clone(unknown[:min(len(unknown), MaxAsk)])
	} else {
		res.Undecided = unknown
	}
	var sumW, hitW int
	for _, p := range r.Pref {
		v, ok := peer[p.K]
		if !ok {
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

// needSensitive: a key missing from the dictionary is treated as sensitive,
// so it never goes into ask.
func needSensitive(sc *Scenario, key string) bool {
	sp, ok := sc.Fields[key]
	return !ok || sp.Sensitive
}

// evalOp evaluates one constraint op. peer is the peer's value, want the
// recorded constraint value. <= >= work on ints and on ordered enums via the
// scenario's enum order; in is scalar membership in a list; has is list
// contains; overlap covers [lo,hi] ranges and arrays.
func evalOp(sc *Scenario, key, op string, peer, want any) bool {
	switch op {
	case "=":
		return EqualValue(peer, want)
	case "!=":
		return !EqualValue(peer, want)
	case "<=", ">=":
		if a, ok := peer.(int64); ok {
			b, ok := want.(int64)
			if !ok {
				return false
			}
			if op == "<=" {
				return a <= b
			}
			return a >= b
		}
		sa, ok1 := peer.(string)
		sb, ok2 := want.(string)
		sp := sc.Fields[key]
		if !ok1 || !ok2 || !sp.Ordered {
			return false
		}
		ia, ib := slices.Index(sp.Enum, sa), slices.Index(sp.Enum, sb)
		if ia < 0 || ib < 0 {
			return false
		}
		if op == "<=" {
			return ia <= ib
		}
		return ia >= ib
	case "in":
		return inList(peer, want)
	case "has":
		return hasVal(peer, want)
	case "overlap":
		return overlapVal(peer, want)
	}
	return false
}

func inList(v, list any) bool {
	switch l := list.(type) {
	case []int64:
		n, ok := v.(int64)
		return ok && slices.Contains(l, n)
	case []string:
		s, ok := v.(string)
		return ok && slices.Contains(l, s)
	}
	return false
}

func hasVal(arr, v any) bool {
	switch a := arr.(type) {
	case []string:
		s, ok := v.(string)
		return ok && slices.Contains(a, s)
	case []int64:
		n, ok := v.(int64)
		return ok && slices.Contains(a, n)
	}
	// A single-valued term (method "meet") has v when it equals v.
	return EqualValue(arr, v)
}

func overlapVal(a, b any) bool {
	ra, aok := a.([]int64)
	rb, bok := b.([]int64)
	if aok && bok && len(ra) == 2 && len(rb) == 2 {
		return ra[0] <= rb[1] && rb[0] <= ra[1]
	}
	as, aok := a.([]string)
	bs, bok := b.([]string)
	if aok && bok {
		for _, x := range as {
			if slices.Contains(bs, x) {
				return true
			}
		}
		return false
	}
	an, aok := a.([]int64)
	bn, bok := b.([]int64)
	if aok && bok {
		for _, x := range an {
			if slices.Contains(bn, x) {
				return true
			}
		}
	}
	return false
}
