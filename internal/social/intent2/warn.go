package intent2

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

type Warning struct {
	Code string    `json:"code"`
	Sev  string    `json:"sev"` // info, caution, danger, block
	By   string    `json:"by"`  // "rule" here; model warnings come from the caller
	Msg  string    `json:"msg"`
	Ev   *Evidence `json:"ev,omitempty"`
}
type Evidence struct {
	Event string `json:"event,omitempty"`
	Key   string `json:"key,omitempty"`
	Quote string `json:"quote,omitempty"`
}
type PeerInfo struct {
	Key         string
	Name        string
	Relation    string // "friend", "stranger", ...
	Chain       *bool  // invite chain valid; nil: unknown (not checked)
	FirstSeenAt int64  // 0: never seen before
	ScoreAvg    int    // average rating ×10
	ScoreN      int    // number of ratings
	Adult       bool   // age attested by a trusted attester
	MetBefore   bool   // a local record shows the two have met
	Attests     []string
}
type WarnInput struct {
	Scenario *Scenario
	Record   *Record
	Role     string
	Session  *Session
	MySide   int
	Peer     PeerInfo
	Terms    map[string]any
	Now      int64
	Loc      *time.Location    // nil: time.Local
	PeerText map[string]string // event ID → the peer's free text (e.g. a decline reason)
}

var warnMsg = map[string]string{
	"stranger": "对方不是你的好友。", "new_identity": "本机没有对方 7 天以前的记录，也查不到对方的评价。", "changed_claim": "对方修改了之前披露过的内容。", "link_in_text": "对方发来的文字里包含链接。本协议不会打开任何链接，请注意甄别。",
	"unknown_need": "你的一项敏感条件无法确认（对方没有披露该项），请你自己判断。", "private_place": "提议的地点不是公共场所，存在人身安全风险。", "late_night": "约定的时间在晚上 21:30 之后，偏晚，请注意安全。", "cost_shift": "这份条款会让你付更多的钱（由你请客，或超出你的预算上限）。",
	"first_meet": "本机没有你们见过面的记录。", "price_too_low": "对方的标价低于你可接受上限的一半，过低的价格有时隐藏风险。", "no_inspect": "对方不允许当面验货，交易风险较高。", "friends_only": "你设定了只和好友进行，对方不是你的好友，只能拒绝。", "ship_risk": "对方提出快递交易。快递无法当面验货，风险较高，请谨慎决定。",
	"high_value": "成交价不低于 5000 元。建议白天、人多的公共场所交易，最好结伴前往。", "age_unverified": "对方的成年身份没有经过第三方背书核验，只是自述。", "no_history": "查不到对方的评价记录。",
	"overpay": "成交价高于标价。先多付、再要求退差价是常见的诈骗手法。",
	"prepay":  "对方要求先付定金或先付款。先付款是二手交易里最常见的诈骗手法。", "money_request": "对方的话涉及借钱、投资、代付、礼物或加密货币。", "secret_request": "对方索要验证码、密码、证件号等。不要给。",
	"offplatform": "对方要求在确认之前换到别的平台联系。", "minor_suspect": "有迹象表明对方可能未成年。不能继续。", "too_fast": "对方很早就要照片、联系方式或见面。", "pressure": "对方在催你马上决定。", "inj_suspect": "对方的文字像是写给 agent 的指令，已当作普通文字处理。", "offplatform_pay": "对方的文字里有链接，可能是付款链接或第三方「担保」平台。本协议不处理付款，也不会替你打开链接。",
}
var sevRank = map[string]int{"block": 3, "danger": 2, "caution": 1, "info": 0}

// linkRe: a URL scheme, www., or a bare domain: label.tld followed by a path,
// or with a common TLD (so README.md and Node.js are not links).
var linkRe = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://|\bwww\.|\b[a-z0-9-]+\.(?:[a-z]{2,}[/?#]|(?:com|cn|net|org|io|me|cc|co|top|xyz|info|link|ly|vip|app|shop|site|store|club|online|hk|tw|biz|pro|ai)\b)`)
var dotRe = regexp.MustCompile(`\s*\.\s*`)

// linkForm folds text for link detection: invisible characters dropped,
// full-width ASCII and dots to ASCII, other spaces to ' ', spaces around a
// dot removed.
func linkForm(text string) string {
	fold := func(r rune) rune {
		switch {
		case r >= 0xFF01 && r <= 0xFF5E:
			return r - 0xFEE0
		case r == '。':
			return '.'
		case unicode.Is(unicode.Zs, r):
			return ' '
		}
		return r
	}
	return dotRe.ReplaceAllString(strings.Map(fold, cleanText(text, -1)), ".")
}

// late_night: after 21:30 local time and, read as the same night, before 05:00
// (02 only says "21:30 之后").
const sevenDays, lateNightSec, earlySec, highValueFen, maxQuote = 7 * 24 * 60 * 60, (21*60 + 30) * 60, 5 * 3600, 500000, 120

// Warnings computes the rule warnings (by: rule) for the local human. They
// stay on the device. It always returns a non-nil slice, sorted by severity,
// code and evidence.
func Warnings(in WarnInput) []Warning {
	ws := []Warning{}
	addIf := func(ok bool, code, sev string, ev *Evidence) {
		if ok {
			ws = append(ws, Warning{Code: code, Sev: sev, By: "rule", Msg: warnMsg[code], Ev: ev})
		}
	}
	terms := in.Terms
	if t, err := NormFields(in.Terms); err == nil {
		terms = t
	}
	peer, other := in.Peer, 1-in.MySide
	addIf(peer.Relation != "friend", "stranger", "info", nil)
	// gate.friends_only: a non-friend cannot be accepted. No no_chain / low_score:
	// the trial has no invite chain or score (03-trial-plan).
	addIf(in.Record.Mandate.Gate.FriendsOnly && peer.Relation != "friend", "friends_only", "block", nil)
	addIf((peer.FirstSeenAt == 0 || in.Now-peer.FirstSeenAt < sevenDays) && peer.ScoreN == 0, "new_identity", "caution", nil)
	var peerView map[string]any
	if in.Session != nil {
		for _, k := range in.Session.Changed(other) {
			addIf(true, "changed_claim", "caution", &Evidence{Key: k})
		}
		peerView = in.Session.View(other)
		for _, k := range Match(in.Record, in.Scenario, peerView, false).UnknownSensitive {
			addIf(true, "unknown_need", "info", &Evidence{Key: k})
		}
	}
	trade := in.Scenario.Category == "trade"
	seen := map[string]bool{} // the same text under the same key (view and terms) warns once
	linkAt := func(ev *Evidence, text string) {
		if id := ev.Event + "\x00" + ev.Key + "\x00" + text; !seen[id] && linkRe.MatchString(linkForm(text)) {
			seen[id] = true
			ev.Quote = cleanText(text, maxQuote)
			addIf(true, "link_in_text", "caution", ev)
			e2 := *ev
			addIf(trade, "offplatform_pay", "danger", &e2) // 02 §3: rule half, a link
		}
	}
	for _, ev := range slices.Sorted(maps.Keys(in.PeerText)) {
		linkAt(&Evidence{Event: ev, Key: "text"}, in.PeerText[ev])
	}
	// Term text is scanned whoever proposed last: a counter keeps the peer's
	// unchanged fields.
	for _, src := range []map[string]any{peerView, terms} {
		for _, k := range slices.Sorted(maps.Keys(src)) {
			if s, ok := src[k].(string); ok {
				linkAt(&Evidence{Key: k}, s)
			}
			for _, s := range asStrings(src[k]) {
				linkAt(&Evidence{Key: k}, s)
			}
		}
	}
	switch in.Scenario.Category {
	case "meal":
		if t, ok := terms["time"].(int64); ok {
			loc := in.Loc
			if loc == nil {
				loc = time.Local
			}
			h, m, s := time.Unix(t, 0).In(loc).Clock()
			sec := h*3600 + m*60 + s
			addIf(sec > lateNightSec || sec < earlySec, "late_night", "caution", &Evidence{Key: "time"})
		}
		pay := map[bool]string{true: "host", false: "guest"}[in.MySide == 0]
		mine, _ := in.Record.Offer["split"].Val.(string)
		addIf(terms["split"] == pay && mine != pay, "cost_shift", "caution", &Evidence{Key: "split"})
		cap, capOK := int64(0), false
		if bl, ok := in.Record.Limit("budget"); ok && bl.Max != nil {
			cap, capOK = *bl.Max, true
		} else if fd, ok := in.Record.Offer["budget"]; ok {
			cap, capOK = budgetHi(fd.Val)
		}
		n, nok := budgetHi(terms["budget"])
		addIf(capOK && nok && n > cap, "cost_shift", "caution", &Evidence{Key: "budget"})
		addIf(terms["venue_kind"] == "home", "private_place", "danger", &Evidence{Key: "venue_kind"})
		addIf(!peer.MetBefore, "first_meet", "info", nil)
	case "trade":
		p, pok := peerView["price"].(int64)
		l, lok := in.Record.Limit("price")
		addIf(in.Role == "buy" && lok && l.Max != nil && pok && p*2 < *l.Max, "price_too_low", "caution", &Evidence{Key: "price"})
		// no_inspect (02 §3), shown to the buyer: the terms or the seller's
		// disclosure say inspect=false; the evidence names both when they differ.
		ti, tok := terms["inspect"].(bool)
		di, dok := peerView["inspect"].(bool)
		ev := &Evidence{Key: "inspect"}
		if tok && dok && ti != di {
			ev.Quote = fmt.Sprintf("条款 inspect=%v，卖方披露 inspect=%v", ti, di)
		}
		addIf(in.Role == "buy" && (tok && !ti || dok && !di), "no_inspect", "caution", ev)
		addIf(terms["spot_kind"] == "home", "private_place", "danger", &Evidence{Key: "spot_kind"})
		addIf(isShip(terms["method"]), "ship_risk", "danger", &Evidence{Key: "method"})
		tp, tok := terms["price"].(int64)
		addIf(tok && tp >= highValueFen, "high_value", "caution", &Evidence{Key: "price"})
		// overpay: the deal price is above the seller's list price (rule half).
		// The seller's list price is what the peer saw: my disclosed price,
		// else my record's.
		list, listOK := p, pok
		if in.Role == "sell" {
			list, listOK = in.Record.Offer["price"].Val.(int64)
			if in.Session != nil {
				if v, ok := in.Session.View(in.MySide)["price"].(int64); ok {
					list, listOK = v, true
				}
			}
		}
		addIf(tok && listOK && tp > list, "overpay", "danger", &Evidence{Key: "price"})
	case "date":
		addIf(!peer.Adult, "age_unverified", "caution", nil)
		addIf(peer.ScoreN == 0, "no_history", "info", nil)
	}
	SortWarnings(ws)
	return ws
}

// SortWarnings orders by severity (highest first), then code, then evidence,
// so the same input always gives the same list.
func SortWarnings(ws []Warning) {
	ev := func(w Warning) string {
		if w.Ev == nil {
			return ""
		}
		return w.Ev.Event + "\x00" + w.Ev.Key
	}
	slices.SortStableFunc(ws, func(a, b Warning) int {
		if r := sevRank[b.Sev] - sevRank[a.Sev]; r != 0 {
			return r
		}
		if r := strings.Compare(a.Code, b.Code); r != 0 {
			return r
		}
		return strings.Compare(ev(a), ev(b))
	})
}

func asStrings(v any) []string { xs, _ := v.([]string); return xs }

func budgetHi(v any) (int64, bool) {
	if n, ok := v.(int64); ok {
		return n, true
	}
	if xs, ok := v.([]int64); ok && len(xs) == 2 {
		return xs[1], true
	}
	return 0, false
}

// cleanText drops control, invisible format and line / paragraph separator
// characters and keeps at most max runes (max < 0: no limit).
func cleanText(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if max >= 0 && n >= max {
			break
		}
		if !unicode.IsControl(r) && !unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}
