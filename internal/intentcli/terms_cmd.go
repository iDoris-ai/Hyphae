package intentcli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// parseValue parses a --set value: a text field (venue, spot) stays the raw
// string, commas included; otherwise int64 if it parses, a comma list as
// []int64 or []string, else a string.
func parseValue(s string, text bool) any {
	if text {
		return s
	}
	s = strings.TrimSpace(s)
	if s == "true" || s == "false" {
		return s == "true"
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	if strings.Contains(s, ",") {
		parts := strings.Split(s, ",")
		allInt := true
		for _, p := range parts {
			if _, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64); err != nil {
				allInt = false
				break
			}
		}
		if allInt {
			out := make([]int64, len(parts))
			for i, p := range parts {
				n, _ := strconv.ParseInt(strings.TrimSpace(p), 10, 64)
				out[i] = n
			}
			return out
		}
		out := make([]string, len(parts))
		for i, p := range parts {
			out[i] = strings.TrimSpace(p)
		}
		return out
	}
	return s
}

// checkTermsOutgoing checks terms keys that exist in my record's offer: the
// value must come from the record (equal, or one item of a recorded list, as
// in a single method picked from ["meet"]) and the field must be sendable at
// stage. Negotiable keys (price, budget, …) are exempt from the recorded
// value — CheckTerms checks those against mandate.limits instead (01 §4.1).
func checkTermsOutgoing(rec *intent2.Record, sc *intent2.Scenario, stage string, terms map[string]any) error {
	mine := map[string]any{}
	for k, v := range terms {
		if sc != nil {
			if _, negotiable := sc.Negotiable[k]; negotiable {
				continue
			}
		}
		fd, ok := rec.Offer[k]
		if !ok {
			continue
		}
		if !termFromRecord(fd.Val, v) {
			return fmt.Errorf("term %q: value is not the recorded value", k)
		}
		mine[k] = fd.Val
	}
	return rec.CheckOutgoing(stage, mine)
}

func termFromRecord(recorded, v any) bool {
	if intent2.EqualValue(recorded, v) {
		return true
	}
	switch list := recorded.(type) {
	case []string:
		s, ok := v.(string)
		return ok && slices.Contains(list, s)
	case []int64:
		n, ok := v.(int64)
		return ok && slices.Contains(list, n)
	}
	return false
}

// showOverLimit renders a terms gate: step "over_limit" lists each key outside
// mandate.limits; a step beyond mandate.auto (why) lists none.
func showOverLimit(over []string, terms map[string]any, why string) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 条款需要人批准 (over_limit / beyond mandate) ===")
		if why != "" {
			fmt.Fprintln(gateOut, why)
		}
		if len(over) > 0 {
			fmt.Fprintln(gateOut, "以下条款超出你的 mandate.limits，需要人亲自批准:")
		}
		for _, k := range over {
			fmt.Fprintf(gateOut, "  %s = %s\n", k, mustJSON(terms[k]))
		}
		fmt.Fprintf(gateOut, "完整条款 terms: %s\n", mustJSON(terms))
	}
}
