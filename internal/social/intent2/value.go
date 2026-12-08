// Package intent2 is the experimental v2 of the intent protocol
// (docs/intent-protocol). Pure logic over verified social.Envelopes: no relay
// I/O, no Nostr kinds, no CLI.
package intent2

import (
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"
)

// Limits on field values (01 §3.1).
const (
	MaxValueText  = 512
	MaxValueItems = 16
)

// A field value is one of: int64, bool, string, []string or []int64. A range
// [lo,hi] is a two-item []int64. JSON numbers must be integers.

// NormValue converts a value decoded by encoding/json (with UseNumber or
// without) or built in Go into its canonical form, and rejects anything else.
func NormValue(v any) (any, error) {
	switch x := v.(type) {
	case bool:
		return x, nil
	case string:
		if utf8.RuneCountInString(x) > MaxValueText {
			return nil, fmt.Errorf("text longer than %d characters", MaxValueText)
		}
		return x, nil
	case int:
		return int64(x), nil
	case int64:
		return x, nil
	case json.Number:
		n, err := x.Int64()
		if err != nil {
			return nil, fmt.Errorf("number %s is not an integer", x)
		}
		return n, nil
	case float64:
		if x != float64(int64(x)) {
			return nil, fmt.Errorf("number %v is not an integer", x)
		}
		return int64(x), nil
	case []string:
		return normList(x, func(s string) (string, error) {
			if utf8.RuneCountInString(s) > MaxValueText {
				return "", fmt.Errorf("text longer than %d characters", MaxValueText)
			}
			return s, nil
		})
	case []int64:
		return normList(x, func(n int64) (int64, error) { return n, nil })
	case []any:
		if len(x) == 0 {
			return nil, fmt.Errorf("empty list")
		}
		first, err := NormValue(x[0])
		if err != nil {
			return nil, err
		}
		switch first.(type) {
		case string:
			out := make([]string, 0, len(x))
			for _, e := range x {
				s, ok := e.(string)
				if !ok {
					return nil, fmt.Errorf("list mixes types")
				}
				out = append(out, s)
			}
			return NormValue(out)
		case int64:
			out := make([]int64, 0, len(x))
			for _, e := range x {
				n, err := NormValue(e)
				i, ok := n.(int64)
				if err != nil || !ok {
					return nil, fmt.Errorf("list mixes types")
				}
				out = append(out, i)
			}
			return NormValue(out)
		}
		return nil, fmt.Errorf("list items must be text or integers")
	}
	return nil, fmt.Errorf("unsupported value type %T", v)
}

func normList[T any](x []T, each func(T) (T, error)) (any, error) {
	if len(x) == 0 || len(x) > MaxValueItems {
		return nil, fmt.Errorf("list must have 1..%d items", MaxValueItems)
	}
	out := make([]T, len(x))
	for i, e := range x {
		v, err := each(e)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// EqualValue reports whether two canonical values are equal.
func EqualValue(a, b any) bool {
	switch x := a.(type) {
	case []string:
		y, ok := b.([]string)
		return ok && slices.Equal(x, y)
	case []int64:
		y, ok := b.([]int64)
		return ok && slices.Equal(x, y)
	}
	return a == b
}

// NormFields normalises a key → value map, checking keys with social rules
// done by the caller. It returns a new map.
func NormFields(m map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(m))
	for k, v := range m {
		n, err := NormValue(v)
		if err != nil {
			return nil, fmt.Errorf("field %q: %w", k, err)
		}
		out[k] = n
	}
	return out, nil
}
