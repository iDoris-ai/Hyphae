package intent2

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

type FinalConfirmation struct {
	V            int            `json:"v"`
	Step         string         `json:"step"`
	Intent       string         `json:"intent"`
	Proposal     string         `json:"proposal,omitempty"`
	Action       string         `json:"action"`
	Terms        map[string]any `json:"terms"`
	Irreversible bool           `json:"irreversible"`
	Reveals      []RevealItem   `json:"reveals"`
	Effects      []string       `json:"effects"`
	Outside      []string       `json:"outside"`
	Given        map[string]any `json:"given"`
	Got          map[string]any `json:"got"`
	Peer         ConfPeer       `json:"peer"`
	Warnings     []Warning      `json:"warnings"`
	MustAck      []string       `json:"must_ack"`
	Choices      []string       `json:"choices"`
	ExpiresAt    int64          `json:"expires_at"`
	// raw terms and reveals behind the cleaned display, for CheckAnswer
	rawTerms, rawReveals map[string]any
}
type RevealItem struct {
	Key string `json:"key"`
	Val any    `json:"val"`
}
type ConfScore struct {
	Avg int `json:"avg"`
	N   int `json:"n"`
}
type ConfPeer struct {
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Relation    string    `json:"relation"`
	Chain       bool      `json:"chain"`
	Score       ConfScore `json:"score"`
	Attests     []string  `json:"attests"`
	FirstSeenAt int64     `json:"first_seen_at"`
}
type Answer struct {
	Choice   string   `json:"choice"`
	Proposal string   `json:"proposal,omitempty"`
	Ack      []string `json:"ack,omitempty"`
}

// ConfirmInput: with a Session, the proposal ID and terms come from its
// current proposal (the one confirm binds to) or, with no proposal, from the
// intent author's card (its negotiable fields; {} for date); ProposalID and
// Terms are used only without a Session.
type ConfirmInput struct {
	Scenario   *Scenario
	Record     *Record
	Session    *Session
	MySide     int
	Peer       PeerInfo
	IntentID   string
	ProposalID string
	Terms      map[string]any
	Now        int64
	Loc        *time.Location    // nil: time.Local
	PeerText   map[string]string // the peer's free text by event ID, for link warnings
	Extra      []Warning         // warnings from outside the rule set (by: model)
}

func BuildConfirmation(in ConfirmInput) FinalConfirmation {
	sc, r := in.Scenario, in.Record
	propID, terms := in.ProposalID, in.Terms
	if s := in.Session; s != nil {
		propID, terms = "", map[string]any{}
		if id, t, _, ok := s.CurrentProposal(); ok {
			propID, terms = id, t
		} else {
			for k, v := range s.View(0) { // A's view starts with the card offer
				if sc.Fields[k].Terms {
					terms[k] = v
				}
			}
		}
	}
	if t, err := NormFields(terms); err == nil && t != nil {
		terms = t
	}
	fc := FinalConfirmation{V: 1, Step: "confirm", Intent: in.IntentID, Proposal: propID,
		Terms: showFields(terms), rawTerms: terms, rawReveals: map[string]any{}, Irreversible: true, Reveals: []RevealItem{},
		Effects: []string{}, Outside: []string{}, Given: map[string]any{}, Got: map[string]any{},
		MustAck: []string{}, Choices: []string{"confirm", "decline", "ask_more"}, ExpiresAt: r.ExpiresAt}
	for k, fd := range r.Offer { // reveal=="confirmed" fields allowed at stage confirmed
		if fd.Reveal == "confirmed" && r.CheckOutgoing("confirmed", map[string]any{k: fd.Val}) == nil {
			fc.Reveals, fc.rawReveals[k] = append(fc.Reveals, RevealItem{k, showFields(map[string]any{k: fd.Val})[k]}), fd.Val
		}
	}
	slices.SortFunc(fc.Reveals, func(a, b RevealItem) int { return strings.Compare(a.Key, b.Key) })
	var mine map[string]any
	if s := in.Session; s != nil {
		card, _ := r.Card()
		mine, fc.Intent = s.View(in.MySide), s.Key().Intent
		given := maps.Clone(mine) // given = my view minus my card offer
		maps.DeleteFunc(given, func(k string, _ any) bool { _, isCard := card[k]; return isCard })
		fc.Given, fc.Got = showFields(given), showFields(s.View(1-in.MySide))
		fc.ExpiresAt = s.expires // the session clock (01 §3.3 rule 9): and Matched+48h once matched
		if s.matchedAt > 0 {
			fc.ExpiresAt = min(s.expires, s.matchedAt+matchedTTL)
		}
	}
	fc.Warnings = Warnings(WarnInput{Scenario: sc, Record: r, Role: r.Role, Session: in.Session,
		MySide: in.MySide, Peer: in.Peer, Terms: fc.Terms, Now: in.Now, Loc: in.Loc, PeerText: in.PeerText})
	for _, w := range in.Extra { // msg from a local template, model text only as a cleaned quote;
		ev := Evidence{} // an unknown sev is block, a spec code keeps its default
		if w.Ev != nil {
			ev = *w.Ev
		}
		m, known := warnMsg[w.Code]
		if !known {
			m, ev.Quote = "本机模型给出了一条未登记的警示，原文见引用。", cmp.Or(w.Msg, ev.Quote)
		}
		sev := strings.ToLower(strings.TrimSpace(w.Sev))
		if _, ok := sevRank[sev]; !ok {
			sev = "block"
		} else if ms := minSev[w.Code]; sevRank[ms] > sevRank[sev] {
			sev = ms
		}
		ev.Quote = cleanText(ev.Quote, maxQuote)
		fc.Warnings = append(fc.Warnings, Warning{Code: w.Code, Sev: sev, By: "model", Msg: m, Ev: &ev})
	}
	SortWarnings(fc.Warnings)
	fc.MustAck = dangerCodes(fc.Warnings)
	switch s := in.Session; {
	case s != nil && (s.Confirmed(in.MySide) || s.StateAt(in.Now).Terminal()):
		fc.Choices = []string{} // the session accepts no confirm or decline now (01 §3.3 rules 6, 8)
	case len(fc.Warnings) > 0 && fc.Warnings[0].Sev == "block": // only decline (01 §4.3)
		fc.Choices = []string{"decline"}
	}
	e := confirmLines[sc.Category]
	fc.Effects, fc.Outside = append([]string{}, e[0]...), append([]string{}, e[1]...)
	fc.Action = buildAction(sc.Category, r, in.MySide, in.Peer.Name, fc.Terms, fc.Got, mine, in.Loc)
	fc.Peer = ConfPeer{Key: in.Peer.Key, Name: show(in.Peer.Name), Relation: in.Peer.Relation, Chain: in.Peer.Chain,
		Score: ConfScore{Avg: in.Peer.ScoreAvg, N: in.Peer.ScoreN}, Attests: append([]string{}, in.Peer.Attests...), FirstSeenAt: in.Peer.FirstSeenAt}
	return fc
}

// minSev: the spec's default sev for the danger and block codes (01 §4.3, 02).
var minSev = map[string]string{"minor_suspect": "block", "no_chain": "danger", "offplatform": "danger",
	"secret_request": "danger", "private_place": "danger", "prepay": "danger", "offplatform_pay": "danger",
	"overpay": "danger", "ship_risk": "danger", "money_request": "danger"}

func dangerCodes(ws []Warning) []string {
	out := []string{}
	for _, w := range ws {
		if w.Sev == "danger" && !slices.Contains(out, w.Code) {
			out = append(out, w.Code)
		}
	}
	return out
}

var confirmLines = map[string][2][]string{
	"meal":  {{"与对方互加为 Hyphae 好友", "人数够了以后建群并把对方拉进去"}, {"订位和结账请自己处理。"}},
	"trade": {{"与对方互加为 Hyphae 好友"}, {"付款不经过本协议。先验货，再付款；不要提前转账，不要扫对方发来的码。", "对方说的成色未经核实，请当面检查。"}},
	"date":  {{"与对方互加为 Hyphae 好友，解除陌生人消息上限"}, {"对方的信息都是自述，未经核实。", "不要转账、借钱或跟着投资。", "第一次见面选白天的公共场所，把行程告诉一位朋友，自己往返。", "随时可以拉黑。"}},
}

var cuisineName = map[string]string{"hotpot": "火锅", "bbq": "烧烤", "sichuan": "川菜", "cantonese": "粤菜",
	"japanese": "日料", "western": "西餐", "noodle": "面", "vegetarian": "素食", "other": "其他"}

const unset = "（未约定）"

func buildAction(category string, r *Record, mySide int, name string, terms, got, mine map[string]any, loc *time.Location) string {
	name = cmp.Or(show(name), "对方")
	str := func(k string) string { s, _ := terms[k].(string); return cmp.Or(show(s), unset) }
	switch category {
	case "meal":
		// split is absolute (02 §2): host = the intent author A (side 0) pays.
		split := map[string]string{"aa": "AA", "host": "由对方请客", "guest": "由你请客"}
		if mySide == 0 {
			split["host"], split["guest"] = "由你请客", "由对方请客"
		}
		var names []string
		for _, x := range asStrings(terms["cuisine"]) {
			names = append(names, cuisineName[x])
		}
		what := "吃" + cmp.Or(strings.Join(names, "、"), "饭")
		n, ok := terms["party"].(int64)
		party := map[bool]string{true: strconv.FormatInt(n, 10), false: unset}[ok]
		sp := cmp.Or(split[str("split")], "分账方式"+unset)
		return fmt.Sprintf("你将与「%s」约定：%s 在「%s」%s，共 %s 人，人均不超过 %s 元，%s。",
			name, fmtTime(terms["time"], loc), str("venue"), what, party, yuan(terms["budget"]), sp)
	case "trade":
		item, _ := got["item"].(string)
		verb := "购买"
		if r.Role == "sell" { // the item text the buyer saw: my disclosed one, else my record's
			item, _ = cmp.Or(mine["item"], r.Offer["item"].Val).(string)
			verb = "交易"
		}
		item = cmp.Or(show(item), "（对方未说明物品）")
		pay := cmp.Or(map[string]string{"on_meet": "当面验货后付款", "on_delivery": "货到付款"}[str("pay_when")], "付款时间"+unset)
		switch {
		case isShip(terms["method"]):
			return fmt.Sprintf("你将与「%s」约定：通过快递%s %s，价格 %s 元，%s。", name, verb, item, yuan(terms["price"]), pay)
		case terms["method"] == "meet":
			return fmt.Sprintf("你将与「%s」约定：%s 在%s当面%s %s，价格 %s 元，%s。",
				name, fmtTime(terms["time"], loc), str("spot"), verb, item, yuan(terms["price"]), pay)
		}
		return fmt.Sprintf("你将与「%s」约定：%s %s，交易方式%s，价格 %s 元，%s。", name, verb, item, unset, yuan(terms["price"]), pay)
	case "date":
		return "你将与对方互加为 Hyphae 好友，之后你们可以直接聊天。对方会看到你的 Hyphae 昵称。" // 02 §4
	}
	return ""
}

// showFields returns a copy with every string (and list item) shown cleaned.
func showFields(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if xs, ok := v.([]string); ok {
			ys := make([]string, len(xs))
			for i, x := range xs {
				ys[i] = show(x)
			}
			v = ys
		} else if x, ok := v.(string); ok {
			v = show(x)
		}
		out[k] = v
	}
	return out
}

// show cleans text for display: no control or invisible characters, and the
// 「」 that frame values in a sentence cannot be closed early by the text.
func show(s string) string {
	return strings.NewReplacer("「", "『", "」", "』").Replace(cleanText(s, -1))
}

// fmtTime renders like the spec examples: "12 月 12 日（周六）18:30".
func fmtTime(v any, loc *time.Location) string {
	t, ok := v.(int64)
	if !ok {
		return "时间" + unset
	}
	lt := time.Unix(t, 0).In(cmp.Or(loc, time.Local))
	return fmt.Sprintf("%d 月 %d 日（周%s）%s", lt.Month(), lt.Day(), string([]rune("日一二三四五六")[lt.Weekday()]), lt.Format("15:04"))
}

func yuan(v any) string {
	n, ok := budgetHi(v) // an int64, or a [lo,hi] budget as its upper bound
	if !ok {
		return unset
	}
	return strings.TrimSuffix(strconv.FormatFloat(float64(n)/100, 'f', 2, 64), ".00")
}

var ErrStaleProposal = errors.New("intent2: proposal changed since the confirmation was shown")
var ErrMissingAck = errors.New("intent2: danger warnings not all acknowledged")
var ErrBlocked = errors.New("intent2: a block warning is present")
var ErrConfirmExpired = errors.New("intent2: confirmation expired")
var ErrNotConfirm = errors.New("intent2: the answer is not confirm")

// CheckAnswer returns nil only for choice confirm still valid against the
// current state in (01 §4.4): proposal, terms and reveals as shown (else
// ErrStaleProposal), not expired, no block, every danger code acknowledged.
func CheckAnswer(fc FinalConfirmation, a Answer, in ConfirmInput) error {
	cur := BuildConfirmation(in)
	switch {
	case a.Choice != "confirm":
		return ErrNotConfirm
	case in.Now > min(fc.ExpiresAt, cur.ExpiresAt):
		return ErrConfirmExpired
	case !slices.Contains(fc.Choices, a.Choice) || !slices.Contains(cur.Choices, a.Choice):
		return ErrNotConfirm
	}
	same := func(x, y map[string]any) bool { return maps.EqualFunc(x, y, EqualValue) } // raw too: cleaning can hide a change
	if a.Proposal != fc.Proposal || cur.Proposal != fc.Proposal || !same(cur.Terms, fc.Terms) ||
		!same(cur.rawTerms, fc.rawTerms) || !same(cur.rawReveals, fc.rawReveals) {
		return ErrStaleProposal
	}
	ws := append(slices.Clone(fc.Warnings), cur.Warnings...)
	for _, w := range ws {
		if r, ok := sevRank[w.Sev]; !ok || r >= sevRank["block"] { // unknown sev: block
			return ErrBlocked
		}
	}
	for _, code := range dangerCodes(ws) { // from the warnings, not must_ack
		if !slices.Contains(a.Ack, code) {
			return ErrMissingAck
		}
	}
	return nil
}
