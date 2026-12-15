package intent2

import (
	"errors"
	"fmt"
)

func (r *Record) Card() (map[string]any, [][3]any) {
	offer := map[string]any{}
	for k, fd := range r.Offer {
		if fd.Tier == "public" && fd.Src != "inferred" {
			offer[k] = fd.Val
		}
	}
	var need [][3]any
	for _, n := range r.Need {
		if n.Tier == "public" && n.Src != "inferred" {
			need = append(need, [3]any{n.K, n.Op, n.V})
		}
	}
	return offer, need
}

func (r *Record) CheckOutgoing(stage string, fields map[string]any) error {
	var errs []error
	for k, v := range fields {
		fd, ok := r.Offer[k]
		if !ok {
			errs = append(errs, fmt.Errorf("field %q is not in the record", k))
			continue
		}
		nv, err := NormValue(v)
		if err != nil || !EqualValue(nv, fd.Val) {
			errs = append(errs, fmt.Errorf("field %q: value is not the recorded value", k))
			continue
		}
		if err := sendOK(stage, fd); err != nil {
			errs = append(errs, fmt.Errorf("field %q: %w", k, err))
		}
	}
	return errors.Join(errs...)
}

func (r *Record) Sendable(stage string) map[string]any {
	out := map[string]any{}
	for k, fd := range r.Offer {
		if sendOK(stage, fd) == nil {
			out[k] = fd.Val
		}
	}
	return out
}

func (r *Record) Limit(key string) (Limit, bool) {
	if r == nil || r.Mandate.Limits == nil {
		return Limit{}, false
	}
	l, ok := r.Mandate.Limits[key]
	return l, ok
}

func sendOK(stage string, fd FieldDesc) error {
	if fd.Src == "inferred" {
		return errors.New("inferred source cannot leave the device")
	}
	switch fd.Tier {
	case "public":
		return nil
	case "private":
		return errors.New("private field cannot leave the device")
	case "match_only":
		if fd.Reveal == "" {
			return errors.New("match_only without reveal cannot leave the device")
		}
		si, ri := levelIndex(stage), levelIndex(fd.Reveal)
		if si < 1 || ri < 1 || si < ri {
			return fmt.Errorf("stage %s is before reveal %s", stage, fd.Reveal)
		}
		return nil
	default:
		return errors.New("bad tier")
	}
}
