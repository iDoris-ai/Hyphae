package intent2

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/iDoris-ai/hyphae/internal/social"
)

const Version = 2 // the only content version this package accepts (01 §3.1)

const (
	MaxCategory = 32
	MaxRole     = 16
	MaxSummary  = 280
	MaxArea     = 64
	MaxGeo      = 6
	MaxParty    = 20
	MaxLifetime = 30 * 24 * 60 * 60
	MaxFields   = 16
	MaxAsk      = 8
	MaxNeed     = 16
	MaxTerms    = 16
	MaxUnset    = 16
	MaxReason   = 280
	MaxPV       = 1000
	MaxRound    = 4 // rounds 0..4, respond being round 0

	categoryChars = "abcdefghijklmnopqrstuvwxyz0123456789-"
	roleChars     = "abcdefghijklmnopqrstuvwxyz_"
	geohashChars  = "0123456789bcdefghjkmnpqrstuvwxyz"
)

var (
	viaValues    = map[string]bool{"agent": true, "human": true}
	declineCodes = map[string]bool{"no_fit": true, "terms": true, "human": true, "safety": true, "busy": true, "timeout": true}
)

// Intent is the public announcement that opens sessions.
type Intent struct {
	social.Header
	Category  string  `json:"category"`
	PV        int     `json:"pv"`
	Role      *string `json:"role,omitempty"`
	Summary   string  `json:"summary"`
	Window    *Window `json:"window,omitempty"`
	Area      *string `json:"area,omitempty"`
	Geo       *string `json:"geo,omitempty"`
	Party     *Party  `json:"party,omitempty"`
	ExpiresAt int64   `json:"expires_at"`
	Offer     Values  `json:"offer,omitempty"`
	Need      Needs   `json:"need,omitempty"`
	Via       string  `json:"via"`
}

// The other bodies.
type (
	Ref struct {
		social.Header
		Intent string `json:"intent"`
	}
	proposalBody struct {
		Ref
		Proposal string `json:"proposal,omitempty"`
	}
	Accept   struct{ proposalBody }
	Confirm  struct{ proposalBody }
	Withdraw struct{ Ref }
	Decline  struct {
		Ref
		Code   string `json:"code"`
		Reason string `json:"reason,omitempty"`
	}
	Respond struct {
		Ref
		Fields Values   `json:"fields"`
		Ask    []string `json:"ask,omitempty"`
		Via    string   `json:"via"`
	}
	Disclose struct {
		Ref
		Round  int      `json:"round"`
		Fields Values   `json:"fields"`
		Ask    []string `json:"ask,omitempty"`
	}
	Propose struct {
		Ref
		Terms      Values   `json:"terms,omitempty"`
		Base       string   `json:"base,omitempty"`
		Set        Values   `json:"set,omitempty"`
		Unset      []string `json:"unset,omitempty"`
		ValidUntil *int64   `json:"valid_until,omitempty"`
	}
	Reveal struct {
		Ref
		Fields Values `json:"fields"`
	}
)

type Message struct {
	Envelope social.Envelope
	Type     string
	Body     any
	Ref      string
}

type body interface {
	validate(createdAt int64) error
	target() string
}

var bodies = map[string]func() body{
	"intent": func() body { return &Intent{} }, "respond": func() body { return &Respond{} },
	"disclose": func() body { return &Disclose{} }, "propose": func() body { return &Propose{} }, "accept": func() body { return &Accept{} },
	"decline": func() body { return &Decline{} }, "withdraw": func() body { return &Withdraw{} }, "confirm": func() body { return &Confirm{} },
	"reveal": func() body { return &Reveal{} },
}

// Parse validates e and decodes its body into a typed message.
func Parse(e social.Envelope) (Message, error) {
	h, err := social.ParseHeaderV(e, Version)
	if err != nil {
		return Message{}, err
	}
	mk, ok := bodies[h.Type]
	if !ok {
		return Message{}, fmt.Errorf("intent2: unknown type %q", h.Type)
	}
	b := mk()
	if err = noEmptyOptional(e.Content); err != nil {
		return Message{}, fmt.Errorf("intent2: %s: %w", h.Type, err)
	}
	if err = social.StrictUnmarshal(e.Content, b); err == nil {
		err = b.validate(e.CreatedAt)
	}
	if err != nil {
		return Message{}, fmt.Errorf("intent2: %s: %w", h.Type, err)
	}
	return Message{Envelope: e, Type: h.Type, Body: b, Ref: b.target()}, nil
}

func (b *Intent) target() string { return "" }
func (r *Ref) target() string    { return r.Intent }

func (b *Intent) validate(at int64) error {
	c, w, a, g, p := b.Category, b.Window, b.Area, b.Geo, b.Party
	return errors.Join(
		errIf(len(c) < 1 || len(c) > MaxCategory || strings.Trim(c, categoryChars) != "",
			"category must be 1..%d characters of a-z, 0-9 and -", MaxCategory),
		errIf(b.PV < 1 || b.PV > MaxPV, "pv must be 1..%d", MaxPV),
		errIf(b.Role != nil && !(runes(*b.Role, 1, MaxRole) && strings.Trim(*b.Role, roleChars) == ""), "role must be 1..%d of a-z and _", MaxRole),
		errIf(!(strings.TrimSpace(b.Summary) != "" && runes(b.Summary, 1, MaxSummary)), "summary must be 1..%d characters", MaxSummary),
		errIf(w != nil && (w.From <= 0 || w.From >= w.To || w.To > at+2*MaxLifetime),
			"window must satisfy 0 < from < to <= created_at+60 days"),
		errIf(a != nil && !(strings.TrimSpace(*a) != "" && runes(*a, 1, MaxArea)), "area must be 1..%d characters", MaxArea),
		errIf(g != nil && !(runes(*g, 1, MaxGeo) && strings.Trim(*g, geohashChars) == ""), "geo must be 1..%d geohash characters", MaxGeo),
		errIf(p != nil && (p.Min < 1 || p.Min > p.Max || p.Max > MaxParty), "party must satisfy 1 <= min <= max <= %d", MaxParty),
		errIf(b.ExpiresAt <= at || b.ExpiresAt > at+MaxLifetime, "expires_at must be after created_at, by at most 30 days"),
		errIf(!viaValues[b.Via], "via must be agent or human"),
		errIf(b.Offer != nil && (len(b.Offer) < 1 || len(b.Offer) > MaxFields), "offer must have 1..%d entries", MaxFields),
		errIf(b.Need != nil && len(b.Need) > MaxNeed, "need: at most %d triples", MaxNeed),
		needShapes(b.Need),
	)
}

func (r *Ref) validate() error {
	return errIf(!social.ValidHex32(r.Intent), "intent reference must be 64 lowercase hex characters")
}

func validProposal(p string) error {
	return errIf(p != "" && !social.ValidHex32(p), "proposal must be 64 lowercase hex characters")
}

func (b *Respond) validate(int64) error {
	return errors.Join(b.Ref.validate(), errIf(!viaValues[b.Via], "via must be agent or human"),
		validFields(b.Fields), validKeys(b.Ask, MaxAsk, "ask"))
}

func (b *Disclose) validate(int64) error {
	return errors.Join(b.Ref.validate(), validFields(b.Fields), validKeys(b.Ask, MaxAsk, "ask"),
		errIf(b.Round < 1 || b.Round > MaxRound, "round must be 1..%d", MaxRound))
}

func (b *Propose) validate(at int64) error {
	return errors.Join(b.Ref.validate(), b.shape(at))
}

func (b *Propose) shape(at int64) error {
	// Full terms only as the opening proposal; a counter carries only changes.
	full := b.Terms != nil && b.Base == "" && b.Set == nil && len(b.Unset) == 0
	counter := b.Terms == nil && social.ValidHex32(b.Base)
	switch {
	case full && (len(b.Terms) < 1 || len(b.Terms) > MaxTerms):
		return fmt.Errorf("terms must have 1..%d entries", MaxTerms)
	case full:
	case counter && len(b.Set) == 0 && len(b.Unset) == 0:
		return errors.New("counter must change something: set and/or unset")
	case counter && len(b.Set) > MaxTerms:
		return fmt.Errorf("set: at most %d entries", MaxTerms)
	case counter:
		if err := validKeys(b.Unset, MaxUnset, "unset"); err != nil {
			return err
		}
		for _, k := range b.Unset {
			if _, dup := b.Set[k]; dup {
				return fmt.Errorf("key %q in both set and unset", k)
			}
		}
	default:
		return errors.New("propose needs either terms or base with set/unset, not both")
	}
	if b.ValidUntil != nil {
		return errIf(*b.ValidUntil <= at, "valid_until must be after created_at")
	}
	return nil
}

func (b *Accept) validate(int64) error {
	return errors.Join(b.Ref.validate(), validProposal(b.Proposal))
}
func (b *Withdraw) validate(int64) error { return b.Ref.validate() }
func (b *Confirm) validate(int64) error {
	return errors.Join(b.Ref.validate(), validProposal(b.Proposal))
}

func (b *Decline) validate(int64) error {
	return errors.Join(b.Ref.validate(),
		errIf(!declineCodes[b.Code], "code must be one of no_fit terms human safety busy timeout"),
		errIf(!runes(b.Reason, 0, MaxReason), "reason exceeds %d characters", MaxReason),
		// 01 §3.2: a no_fit decline never says why (it could leak a private constraint).
		errIf(b.Code == "no_fit" && b.Reason != "", "decline no_fit must not carry a reason"))
}

func (b *Reveal) validate(int64) error { return errors.Join(b.Ref.validate(), validFields(b.Fields)) }

func validFields(f Values) error {
	return errIf(len(f) < 1 || len(f) > MaxFields, "fields must have 1..%d entries", MaxFields)
}

func validKeys(list []string, max int, label string) error {
	if len(list) > max {
		return fmt.Errorf("%s: at most %d keys", label, max)
	}
	seen := map[string]bool{}
	for _, k := range list {
		if !social.ValidKey(k) || seen[k] {
			return fmt.Errorf("%s: invalid or duplicate key %q", label, k)
		}
		seen[k] = true
	}
	return nil
}

func runes(s string, min, max int) bool { n := utf8.RuneCountInString(s); return n >= min && n <= max }

func errIf(bad bool, format string, args ...any) error {
	if bad {
		return fmt.Errorf(format, args...)
	}
	return nil
}

// optionalKeys are the body keys that may be left out. Present, they must not
// be empty: "proposal":"" or "base":"" would otherwise read as absent and
// change what the message means (01 §3.3 rule 1).
var optionalKeys = []string{"role", "area", "geo", "offer", "need", "ask", "proposal", "base", "set", "unset", "terms", "reason"}

func noEmptyOptional(raw []byte) error {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return err
	}
	for _, k := range optionalKeys {
		switch v, ok := top[k]; {
		case !ok:
		case string(v) == `""`, string(v) == `[]`, string(v) == `{}`:
			return fmt.Errorf("%s is present but empty; leave it out instead", k)
		}
	}
	return nil
}

// needShapes checks each need triple's value against its op (01 §2.4): in
// takes a list, overlap a list or range, has / = / != a single value, and
// <= / >= an integer or an enum name.
func needShapes(ns Needs) error {
	for _, n := range ns {
		_, isList := n.Val.([]string)
		_, isInts := n.Val.([]int64)
		list := isList || isInts
		_, isStr := n.Val.(string)
		_, isInt := n.Val.(int64)
		ok := true
		switch n.Op {
		case "in", "overlap":
			ok = list
		case "has", "=", "!=":
			ok = !list
		case "<=", ">=":
			ok = isInt || isStr
		}
		if !ok {
			return fmt.Errorf("need %q: value does not fit op %q", n.Key, n.Op)
		}
	}
	return nil
}
