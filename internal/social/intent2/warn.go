package intent2

import (
	"slices"
	"strings"
	"time"
	"unicode"
)

type Warning struct {
	Code string    `json:"code"`
	Sev  string    `json:"sev"` // info, caution, danger, block
	By   string    `json:"by"`  // always "rule"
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
	Chain       bool
	FirstSeenAt int64
	ScoreAvg    int  // average rating ×10
	ScoreN      int  // number of ratings
	Adult       bool // age attested by a trusted attester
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
	Loc      *time.Location
	PeerText map[string]string
}

var warnMsg = map[string]string{
	"stranger": "对方不是你的好友。", "new_identity": "对方在 7 天内才第一次出现，而且还没有任何评价记录。", "changed_claim": "对方修改了之前披露过的内容。", "link_in_text": "对方发来的文字里包含链接。本协议不会打开任何链接，请注意甄别。",
	"unknown_need": "你的一项敏感条件无法确认（对方没有披露该项），请你自己判断。", "private_place": "提议的地点不是公共场所，存在人身安全风险。", "late_night": "约定的时间在晚上 21:30 之后，偏晚，请注意安全。", "cost_shift": "这份条款会让你付更多的钱（由你请客，或超出你的预算上限）。",
	"first_meet": "你们还没有见过面。", "price_too_low": "对方的标价低于你可接受上限的一半，过低的价格有时隐藏风险。", "no_inspect": "对方不允许当面验货，交易风险较高。", "ship_risk": "对方提出快递交易。快递无法当面验货，风险较高，请谨慎决定。",
	"high_value": "成交价不低于 5000 元。建议白天、人多的公共场所交易，最好结伴前往。", "age_unverified": "对方的成年身份没有第三方背书，只是自述。", "no_history": "对方还没有任何评价记录。",
}
var sevRank = map[string]int{"block": 3, "danger": 2, "caution": 1, "info": 0}

const sevenDays, lateNightMin, highValueFen, maxQuote = 7 * 24 * 60 * 60, 21*60 + 30, 500000, 120

func Warnings(in WarnInput) []Warning {
	var ws []Warning
	addIf := func(ok bool, code, sev string, ev *Evidence) {
		if ok {
			ws = append(ws, Warning{Code: code, Sev: sev, By: "rule", Msg: warnMsg[code], Ev: ev})
		}
	}
	peer, other := in.Peer, 1-in.MySide
	addIf(peer.Relation != "friend", "stranger", "info", nil)
	addIf(peer.FirstSeenAt > 0 && in.Now-peer.FirstSeenAt < sevenDays && peer.ScoreN == 0, "new_identity", "caution", nil)
	var peerView map[string]any
	if in.Session != nil {
		for _, k := range in.Session.Changed(other) {
			addIf(true, "changed_claim", "caution", &Evidence{Key: k})
		}
		peerView = in.Session.View(other)
		for _, k := range Match(in.Record, in.Scenario, peerView, true).UnknownSensitive {
			addIf(true, "unknown_need", "info", &Evidence{Key: k})
		}
	}
	p, pok := peerView["price"].(int64)
	l, lok := in.Record.Limit("price")
	ins, iok := peerView["inspect"].(bool)
	if in.Scenario.Category == "trade" && peerView != nil {
		addIf(in.Role == "buy" && lok && l.Max != nil && pok && p < *l.Max/2, "price_too_low", "caution", &Evidence{Key: "price"})
		addIf(iok && !ins, "no_inspect", "caution", &Evidence{Key: "inspect"})
	}
	for ev, text := range in.PeerText {
		if strings.Contains(text, "http://") || strings.Contains(text, "https://") || strings.Contains(text, "www.") {
			addIf(true, "link_in_text", "caution", &Evidence{Event: ev, Key: "text", Quote: cleanQuote(text)})
		}
	}
	switch in.Scenario.Category {
	case "meal":
		if t, ok := in.Terms["time"].(int64); ok && in.Loc != nil {
			lt := time.Unix(t, 0).In(in.Loc)
			addIf(lt.Hour()*60+lt.Minute() > lateNightMin, "late_night", "caution", &Evidence{Key: "time"})
		}
		addIf(in.Terms["split"] == map[bool]string{true: "host", false: "guest"}[in.MySide == 0], "cost_shift", "caution", &Evidence{Key: "split"})
		bl, blok := in.Record.Limit("budget")
		n, nok := budgetHi(in.Terms["budget"])
		addIf(blok && bl.Max != nil && nok && n > *bl.Max, "cost_shift", "caution", &Evidence{Key: "budget"})
		addIf(in.Terms["venue_kind"] == "home", "private_place", "danger", &Evidence{Key: "venue_kind"})
		addIf(peer.Relation != "friend", "first_meet", "info", nil)
	case "trade":
		addIf(in.Terms["spot_kind"] == "home", "private_place", "danger", &Evidence{Key: "spot_kind"})
		addIf(isShip(in.Terms["method"]), "ship_risk", "danger", &Evidence{Key: "method"})
		tp, tok := in.Terms["price"].(int64)
		addIf(tok && tp >= highValueFen, "high_value", "caution", &Evidence{Key: "price"})
	case "date":
		addIf(!peer.Adult, "age_unverified", "caution", nil)
		addIf(peer.ScoreN == 0, "no_history", "info", nil)
	}
	slices.SortStableFunc(ws, func(a, b Warning) int {
		if r := sevRank[b.Sev] - sevRank[a.Sev]; r != 0 {
			return r
		}
		return strings.Compare(a.Code, b.Code)
	})
	return ws
}
func budgetHi(v any) (int64, bool) {
	if n, ok := v.(int64); ok {
		return n, true
	}
	if xs, ok := v.([]int64); ok && len(xs) == 2 {
		return xs[1], true
	}
	return 0, false
}
func cleanQuote(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n >= maxQuote {
			break
		}
		if !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			b.WriteRune(r)
			n++
		}
	}
	return b.String()
}
