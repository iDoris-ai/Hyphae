package intent2

import (
	"errors"
	"fmt"
	"slices"
	"unicode/utf8"
)

// Card projects the record's offer and need for the public intent card. The
// caller adds summary, window, area, geo, party and expires_at; goal, mandate,
// prov and pref never go on the card. Values are copies.
func (r *Record) Card() (map[string]any, [][3]any) {
	sc, _ := Lookup(r.Category, r.PV)
	offer := map[string]any{}
	for k, fd := range r.Offer {
		if sendOK(sc, r.Role, k, "public", fd) == nil {
			offer[k] = cloneValue(fd.Val)
		}
	}
	var need [][3]any
	for _, n := range r.Need {
		if n.Tier == "public" && srcOK(n.Src, true) && publicNeed(sc, n) {
			need = append(need, [3]any{n.K, n.Op, cloneValue(n.V)})
		}
	}
	return offer, need
}

// CheckOutgoing checks respond / disclose fields at stage "r0".."r4", and the
// reveal message at stage "confirmed", which carries only reveal-only fields
// at reveal=confirmed. Every value must be the recorded one. It also checks
// record values used as propose terms, so it does not refuse terms-only keys:
// the respond / disclose pick does (intentcli fieldsFromRecord).
func (r *Record) CheckOutgoing(stage string, fields map[string]any) error {
	sc, _ := Lookup(r.Category, r.PV)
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
		if err := sendOK(sc, r.Role, k, stage, fd); err != nil {
			errs = append(errs, fmt.Errorf("field %q: %w", k, err))
		}
	}
	return errors.Join(errs...)
}

// Sendable lists the fields CheckOutgoing would pass at stage. Values are copies.
func (r *Record) Sendable(stage string) map[string]any {
	sc, _ := Lookup(r.Category, r.PV)
	out := map[string]any{}
	for k, fd := range r.Offer {
		if sendOK(sc, r.Role, k, stage, fd) == nil {
			out[k] = cloneValue(fd.Val)
		}
	}
	return out
}

func (r *Record) Limit(key string) (Limit, bool) {
	if r == nil || r.Mandate.Limits == nil {
		return Limit{}, false
	}
	l, ok := r.Mandate.Limits[key]
	cp := func(p *int64) *int64 {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	return Limit{Min: cp(l.Min), Max: cp(l.Max), From: cp(l.From), To: cp(l.To)}, ok
}

// publicNeed: a need goes on the card only if the dictionary lets the field be public and the op and value fit it.
func publicNeed(sc *Scenario, n Constraint) bool {
	if sc == nil {
		return false
	}
	sp, ok := sc.Fields[n.K]
	return ok && sp.Widest == "public" && !sp.Sensitive && !sp.RevealOnly && condOK(sp, n.Op, n.V)
}

// sendOK re-checks the dictionary as well as the record, so a record that
// skipped Validate still cannot leak a sensitive, unknown or too-wide field.
func sendOK(sc *Scenario, role, k, stage string, fd FieldDesc) error {
	si := levelIndex(stage)
	if si < 0 {
		return fmt.Errorf("unknown stage %q", stage)
	}
	if !knownSrc(fd.Src) || fd.Src == "inferred" {
		return errors.New("inferred or unknown source cannot leave the device")
	}
	if sc == nil {
		return errors.New("unknown scenario")
	}
	sp, ok := sc.Fields[k]
	if !ok || sp.Sensitive || sc.CheckValue(k, fd.Val) != nil {
		return errors.New("unknown, sensitive or invalid field cannot leave the device")
	}
	if !tierOK(fd.Tier, fd.Reveal) || tooWide(fd, sp) {
		return fmt.Errorf("tier is wider than %q", sp.Widest)
	}
	lvl := fd.Tier
	switch fd.Tier {
	case "public":
	case "private":
		return errors.New("private field cannot leave the device")
	case "match_only":
		if fd.Reveal == "" {
			return errors.New("match_only without reveal cannot leave the device")
		}
		lvl = fd.Reveal
	}
	li, last := levelIndex(lvl), len(disclosure)-1
	if li < 0 || si < li {
		return fmt.Errorf("stage %s is before reveal %s", stage, lvl)
	}
	must := slices.Contains(sc.MustDisclose[role], k)
	if must && (li == last || !srcOK(fd.Src, true)) || sp.RevealOnly && li != last {
		return errors.New("must-disclose fields need said/confirmed before accept; reveal-only fields wait for confirmed")
	}
	if (si == last) != (li == last) || si == last && !sp.RevealOnly {
		return errors.New("only reveal-only fields at reveal=confirmed go in the reveal message, and only there")
	}
	return nil
}

// GeoMax is the longest public geo a card may carry: 5 geohash characters
// (about 5 km), 4 for date (city level); Record.Validate applies the same caps
// on publish, CheckCard on receipt (01 §2.2).
func GeoMax(category string) int {
	if category == "date" {
		return 4
	}
	return 5
}

// CheckCard checks a received card against its dictionary: the geo cap, every
// offer key an offer field the dictionary lets be public (not terms-only,
// sensitive or reveal-only) with a valid value, and every need on such a key
// with an op and value that fit it (as Card and publicNeed allow on publish). A card that fails is not listed or answered.
func (s *Scenario) CheckCard(b *Intent) error {
	if b.Geo != nil && utf8.RuneCountInString(*b.Geo) > GeoMax(s.Category) {
		return fmt.Errorf("geo is longer than %d characters", GeoMax(s.Category))
	}
	for k, v := range b.Offer {
		if sp, ok := s.Fields[k]; !ok || !sp.Offer || sp.Widest != "public" || sp.Sensitive || sp.RevealOnly || s.CheckValue(k, v) != nil {
			return fmt.Errorf("offer %q is not a valid offer field", k)
		}
	}
	for _, n := range b.Need {
		if sp, ok := s.Fields[n.Key]; !ok || sp.Widest != "public" || sp.Sensitive || sp.RevealOnly || !condOK(sp, n.Op, n.Val) {
			return fmt.Errorf("need on %q does not fit the dictionary", n.Key)
		}
	}
	return nil
}
