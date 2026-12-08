package intentcli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

// parseValue parses a --set value: int64 if it parses, a comma list as
// []int64 or []string, otherwise a string.
func parseValue(s string) (any, error) {
	if s == "true" || s == "false" {
		return s == "true", nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, nil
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
			return out, nil
		}
		out := make([]string, len(parts))
		for i, p := range parts {
			out[i] = strings.TrimSpace(p)
		}
		return out, nil
	}
	return s, nil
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

// showOverLimit renders the over_limit gate (step "over_limit"): each key
// outside mandate.limits is listed.
func showOverLimit(over []string, terms map[string]any) func() {
	return func() {
		fmt.Fprintln(gateOut, "=== 条款超出授权范围 (over_limit) ===")
		fmt.Fprintln(gateOut, "以下条款超出你的 mandate.limits，需要人亲自批准:")
		for _, k := range over {
			fmt.Fprintf(gateOut, "  %s = %s\n", k, mustJSON(terms[k]))
		}
		fmt.Fprintf(gateOut, "完整条款 terms: %s\n", mustJSON(terms))
	}
}
