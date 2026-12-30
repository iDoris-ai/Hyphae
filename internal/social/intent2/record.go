package intent2

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/iDoris-ai/hyphae/internal/social"
)

type Record struct {
	V          int                  `json:"v"`
	IID        string               `json:"iid"`
	Category   string               `json:"category"`
	PV         int                  `json:"pv"`
	Role       string               `json:"role,omitempty"`
	Principal  Principal            `json:"principal"`
	Agent      Agent                `json:"agent"`
	Goal       string               `json:"goal,omitempty"`
	Summary    string               `json:"summary"`
	ApprovedAt int64                `json:"approved_at"`
	Window     *Window              `json:"window,omitempty"`
	Area       string               `json:"area,omitempty"`
	Geo        string               `json:"geo,omitempty"`
	Party      *Party               `json:"party,omitempty"`
	ExpiresAt  int64                `json:"expires_at"`
	Prov       map[string]string    `json:"prov,omitempty"`
	Offer      map[string]FieldDesc `json:"offer"`
	Need       []Constraint         `json:"need"`
	Pref       []Pref               `json:"pref"`
	Mandate    Mandate              `json:"mandate"`
}

type Principal struct {
	Key   string `json:"key"`
	Adult bool   `json:"adult"`
}
type Agent struct {
	Name string `json:"name"`
	Ver  string `json:"ver"`
}
type FieldDesc struct {
	Val    any    `json:"val"`
	Tier   string `json:"tier"`
	Reveal string `json:"reveal,omitempty"`
	Src    string `json:"src"`
	Conf   *int   `json:"conf,omitempty"`
	Quote  string `json:"quote,omitempty"`
}
type Constraint struct {
	K    string `json:"k"`
	Op   string `json:"op"`
	V    any    `json:"v"`
	Tier string `json:"tier"`
	Src  string `json:"src"`
}
type Pref struct {
	K    string `json:"k"`
	Op   string `json:"op"`
	V    any    `json:"v"`
	W    int    `json:"w"`
	Src  string `json:"src"`
	Conf *int   `json:"conf,omitempty"`
}

func ParseRecord(b []byte) (*Record, error) {
	if err := social.StrictUnmarshal(json.RawMessage(b), new(json.RawMessage)); err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	r := Record{Mandate: Mandate{Gate: Gate{Chain: true}, Proposals: 3}} // 01 §2.5 defaults; Validate rejects other missing values
	if err := dec.Decode(&r); err != nil {
		return nil, err
	}
	if s, ok := Lookup(r.Category, r.PV); ok {
		s.mandateDefaults(&r.Mandate)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("trailing data after JSON object")
	}
	if err := canonRecord(&r); err != nil {
		return nil, err
	}
	return &r, nil
}

func canonRecord(r *Record) error {
	var errs []error
	for k, fd := range r.Offer {
		v, err := NormValue(fd.Val)
		if err != nil {
			errs = append(errs, fmt.Errorf("offer %s: %w", k, err))
			continue
		}
		fd.Val = v
		r.Offer[k] = fd
	}
	for i := range r.Need {
		v, err := NormValue(r.Need[i].V)
		if err != nil {
			errs = append(errs, fmt.Errorf("need %d: %w", i, err))
			continue
		}
		r.Need[i].V = v
	}
	for i := range r.Pref {
		v, err := NormValue(r.Pref[i].V)
		if err != nil {
			errs = append(errs, fmt.Errorf("pref %d: %w", i, err))
			continue
		}
		r.Pref[i].V = v
	}
	return errors.Join(errs...)
}

func (r *Record) Validate(now int64) error {
	var errs []error
	add := func(bad bool, format string, args ...any) {
		if bad {
			errs = append(errs, fmt.Errorf(format, args...))
		}
	}
	s, ok := Lookup(r.Category, r.PV)
	add(!ok, "unknown scenario %s pv %d", r.Category, r.PV)
	if ok {
		badRole := (len(s.Roles) == 0 && r.Role != "") || (len(s.Roles) > 0 && !slices.Contains(s.Roles, r.Role))
		add(badRole, "role %q is not valid for %s", r.Role, r.Category)
	}
	add(r.V != 1, "v must be 1")
	add(!hex32(r.IID), "iid must be 32 lowercase hex characters")
	add(strings.TrimSpace(r.Summary) == "" || utf8.RuneCountInString(r.Summary) > 280, "summary must be 1..280 characters")
	add(utf8.RuneCountInString(r.Goal) > 280, "goal exceeds 280 characters")
	add(r.ApprovedAt <= 0 || r.ApprovedAt > now+social.MaxClockSkew, "approved_at must be positive and not in the future")
	add(r.Window != nil && (r.Window.From <= 0 || r.Window.From >= r.Window.To || r.Window.To > now+2*MaxLifetime),
		"window must satisfy 0 < from < to <= now+60 days")
	add(r.Area != "" && (strings.TrimSpace(r.Area) == "" || utf8.RuneCountInString(r.Area) > 64), "area must be 1..64 characters")
	add(r.Party != nil && (r.Party.Min < 1 || r.Party.Min > r.Party.Max || r.Party.Max > 20), "party must satisfy 1 <= min <= max <= 20")
	add(r.ExpiresAt <= now || r.ExpiresAt > now+MaxLifetime, "expires_at must be within 30 days after now")
	geoMax := 5
	if r.Category == "date" {
		geoMax = 4
	}
	add(utf8.RuneCountInString(r.Geo) > geoMax || strings.Trim(r.Geo, geohashChars) != "", "public geo must be at most %d geohash characters", geoMax)
	present := map[string]bool{"window": r.Window != nil, "area": r.Area != "", "party": r.Party != nil}
	for k := range r.Prov {
		_, known := present[k]
		add(!known, "prov.%s is not a provenance key", k)
	}
	for _, k := range []string{"window", "area", "party"} {
		src := r.Prov[k]
		add((present[k] || src != "") && src != "said" && src != "confirmed", "prov.%s must be said or confirmed", k)
	}
	if s != nil {
		ai, mi := slices.Index(autoOrder, r.Mandate.Auto), slices.Index(autoOrder, s.MaxAuto)
		add(ai < 0 || mi < 0 || ai > mi, "mandate.auto %q is above %s", r.Mandate.Auto, s.MaxAuto)
		add(ai >= 1 && !s.boundsSet(r.Mandate.Limits), "mandate.auto %s needs the role's negotiable bounds", r.Mandate.Auto)
		add(s.AdultOnly && !r.Principal.Adult, "principal.adult is required")
		must := s.MustDisclose[r.Role]
		for _, k := range s.Required[r.Role] {
			switch k {
			case "summary":
			case "window", "area", "party":
				add(!present[k], "required %s is missing", k)
			default:
				fd, found := r.Offer[k]
				add(!found || !srcOK(fd.Src, slices.Contains(must, k)), "required offer %s is missing or has src %q", k, fd.Src)
			}
		}
		for k, l := range r.Mandate.Limits {
			add(!limitOK(s, r.Role, k, l), "mandate.limits.%s is not a valid bound", k)
		}
		for _, k := range must {
			fd, found := r.Offer[k]
			li := levelIndex(fd.Reveal)
			early := fd.Tier == "public" || (fd.Tier == "match_only" && li >= 1 && li <= 5)
			add(!found || !srcOK(fd.Src, true) || !early, "must-disclose %s needs src said/confirmed and a tier sent before accept", k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(r.Offer)) {
		fd := r.Offer[k]
		add(!knownSrc(fd.Src), "offer %s: src %q", k, fd.Src)
		add(!confOK(fd.Src, fd.Conf), "offer %s: inferred requires conf 0..100; conf is only allowed on inferred", k)
		add(fd.Src == "inferred" && fd.Tier == "public", "offer %s: inferred cannot be public", k)
		add(!tierOK(fd.Tier, fd.Reveal), "offer %s: tier %q reveal %q", k, fd.Tier, fd.Reveal)
		if s == nil {
			continue
		}
		sp, known := s.Fields[k]
		add(!known && fd.Src != "inferred", "offer %s: not in the dictionary", k)
		if !known {
			continue
		}
		if err := s.CheckValue(k, fd.Val); err != nil {
			add(true, "%s", err.Error())
		}
		add(tooWide(fd, sp), "offer %s: wider than %s", k, sp.Widest)
		add(sp.Sensitive && !sensitiveOK(fd), "offer %s: sensitive fields stay on device", k)
	}
	for i, n := range r.Need {
		add(!srcOK(n.Src, n.Tier == "public"), "need %d: src %q", i, n.Src)
		add(n.Tier != "public" && n.Tier != "match_only", "need %d: tier %q", i, n.Tier)
		if s != nil {
			sp, known := s.Fields[n.K]
			add(!known || !condOK(sp, n.Op, n.V), "need %d: %s %s does not fit the dictionary", i, n.K, n.Op)
			add(n.Tier == "public" && sp.Widest != "public", "need %d: %s cannot be a public constraint", i, n.K)
		}
	}
	for i, p := range r.Pref {
		add(!knownSrc(p.Src), "pref %d: src %q", i, p.Src)
		add(p.W < 1 || p.W > 5, "pref %d: weight must be 1..5", i)
		add(!confOK(p.Src, p.Conf), "pref %d: inferred requires conf 0..100; conf is only allowed on inferred", i)
		if s != nil {
			sp, known := s.Fields[p.K]
			add(!known || !condOK(sp, p.Op, p.V), "pref %d: %s %s does not fit the dictionary", i, p.K, p.Op)
		}
	}
	add(r.Mandate.Proposals < 0 || r.Mandate.Proposals > 3, "proposals must be 0..3")
	add(r.Mandate.Peers < 1, "peers must be >= 1")
	return errors.Join(errs...)
}

func confOK(src string, conf *int) bool {
	return (src == "inferred") == (conf != nil) && (conf == nil || *conf >= 0 && *conf <= 100)
}
func knownSrc(src string) bool {
	return src == "said" || src == "confirmed" || src == "default" || src == "inferred"
}
func srcOK(src string, noDefault bool) bool {
	return src == "said" || src == "confirmed" || (src == "default" && !noDefault)
}
func sensitiveOK(fd FieldDesc) bool {
	return fd.Tier == "private" || (fd.Tier == "match_only" && fd.Reveal == "")
}
func tierOK(tier, reveal string) bool {
	switch tier {
	case "public", "private":
		return reveal == ""
	case "match_only":
		return reveal == "" || levelIndex(reveal) > 0
	default:
		return false
	}
}

// tooWide: the tier is wider than the dictionary allows; a field without the offer flag is never public.
func tooWide(fd FieldDesc, sp FieldSpec) bool {
	if fd.Tier == "public" && !sp.Offer {
		return true
	}
	if fd.Tier == "private" || (fd.Tier == "match_only" && fd.Reveal == "") {
		return false
	}
	if sp.Widest == "" { // not on the ladder: terms-only values travel only in a propose
		return true
	}
	lvl := fd.Tier
	if fd.Tier == "match_only" {
		lvl = fd.Reveal
	}
	wi, li := levelIndex(sp.Widest), levelIndex(lvl)
	return wi >= 0 && li >= 0 && li < wi
}
func hex32(s string) bool { return len(s) == 32 && strings.Trim(s, "0123456789abcdef") == "" }
