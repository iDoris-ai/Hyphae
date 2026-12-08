package intent2

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestNormValue(t *testing.T) {
	for _, c := range []struct {
		in   any
		want any
		ok   bool
	}{
		{true, true, true},
		{"x", "x", true},
		{strings.Repeat("字", MaxValueText+1), nil, false},
		{42, int64(42), true},
		{json.Number("9007199254740993"), int64(9007199254740993), true}, // beyond float64 precision
		{json.Number("1.5"), nil, false},
		{1.5, nil, false},
		{math.Inf(1), nil, false},
		{[]any{"a", "b"}, []string{"a", "b"}, true},
		{[]any{json.Number("1"), json.Number("2")}, []int64{1, 2}, true},
		{[]any{"a", json.Number("1")}, nil, false},
		{[]any{}, nil, false},
		{make([]string, MaxValueItems+1), nil, false},
		{map[string]any{}, nil, false},
		{nil, nil, false},
	} {
		got, err := NormValue(c.in)
		if (err == nil) != c.ok || (c.ok && !EqualValue(got, c.want)) {
			t.Errorf("NormValue(%v) = %v, %v; want %v ok=%v", c.in, got, err, c.want, c.ok)
		}
	}
}

func TestValuesAndNeedsDecode(t *testing.T) {
	var v Values
	if err := json.Unmarshal([]byte(`{"price":9007199254740993,"method":["meet"]}`), &v); err != nil ||
		v["price"] != int64(9007199254740993) || !EqualValue(v["method"], []string{"meet"}) {
		t.Fatalf("values = %v, %v", v, err)
	}
	for _, bad := range []string{`{"Price":1}`, `{"a":1.5}`, `{"a":{"b":1}}`} {
		if err := json.Unmarshal([]byte(bad), &v); err == nil {
			t.Errorf("values %s accepted", bad)
		}
	}
	var n Needs
	if err := json.Unmarshal([]byte(`[["price","<=",350000],["method","has","meet"]]`), &n); err != nil ||
		len(n) != 2 || n[0].Val != int64(350000) || n[1].Op != "has" {
		t.Fatalf("needs = %v, %v", n, err)
	}
	for _, bad := range []string{`[["price","<",1]]`, `[["price","<="]]`, `[["Bad","=",1]]`, `[["a","=",1.5]]`} {
		if err := json.Unmarshal([]byte(bad), &n); err == nil {
			t.Errorf("needs %s accepted", bad)
		}
	}
}
