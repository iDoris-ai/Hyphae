package intent2

import (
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
type ConfirmInput struct {
	Scenario   *Scenario
	Record     *Record
	Session    *Session
	MySide     int
	Peer       PeerInfo
	Chain      bool
	IntentID   string
	ProposalID string
	Terms      map[string]any
	Now        int64
	Loc        *time.Location
}

func BuildConfirmation(in ConfirmInput) FinalConfirmation {
	sc, r := in.Scenario, in.Record
	fc := FinalConfirmation{V: 1, Step: "confirm", Intent: in.IntentID, Proposal: in.ProposalID,
		Terms: maps.Clone(in.Terms), Irreversible: true, Reveals: []RevealItem{},
		Effects: []string{}, Outside: []string{}, Given: map[string]any{}, Got: map[string]any{},
		Warnings: []Warning{}, MustAck: []string{}, Choices: []string{"confirm", "decline", "ask_more"}}
	if fc.Terms == nil {
		fc.Terms = map[string]any{}
	}
	for k, fd := range r.Offer { // reveal=="confirmed" fields allowed at stage confirmed
		if fd.Reveal == "confirmed" && r.CheckOutgoing("confirmed", map[string]any{k: fd.Val}) == nil {
			fc.Reveals = append(fc.Reveals, RevealItem{k, fd.Val})
		}
	}
	slices.SortFunc(fc.Reveals, func(a, b RevealItem) int { return strings.Compare(a.Key, b.Key) })
	if in.Session != nil {
		card, _ := r.Card()
		for k, v := range in.Session.View(in.MySide) { // given = my view minus my card offer
			if _, isCard := card[k]; !isCard {
				fc.Given[k] = v
			}
		}
		fc.Got = in.Session.View(1 - in.MySide)
	}
	fc.Warnings = Warnings(WarnInput{Scenario: sc, Record: r, Role: r.Role, Session: in.Session,
		MySide: in.MySide, Peer: in.Peer, Terms: fc.Terms, Now: in.Now, Loc: in.Loc})
	for _, w := range fc.Warnings {
		if w.Sev == "danger" {
			fc.MustAck = append(fc.MustAck, w.Code)
		}
	}
	if e, ok := confirmLines[sc.Category]; ok {
		fc.Effects, fc.Outside = e[0], e[1]
	}
	myItem, _ := r.Offer["item"].Val.(string)
	fc.Action = buildAction(sc.Category, in.Peer.Name, fc.Terms, fc.Got, in.Loc, myItem)
	fc.Peer = ConfPeer{Key: in.Peer.Key, Name: in.Peer.Name, Relation: in.Peer.Relation, Chain: in.Chain,
		Score: ConfScore{Avg: in.Peer.ScoreAvg, N: in.Peer.ScoreN}, Attests: []string{}, FirstSeenAt: in.Peer.FirstSeenAt}
	fc.ExpiresAt = min(r.ExpiresAt, in.Now+matchedTTL)
	return fc
}

var confirmLines = map[string][2][]string{
	"meal":  {{"与对方互加为 Hyphae 好友", "人数够了以后建群并把对方拉进去"}, {"订位和结账请自己处理。"}},
	"trade": {{"与对方互加为 Hyphae 好友"}, {"付款不经过本协议。先验货，再付款；不要提前转账，不要扫对方发来的码。", "对方说的成色未经核实，请当面检查。"}},
	"date":  {{"与对方互加为 Hyphae 好友，解除陌生人消息上限"}, {"对方的信息都是自述，未经核实。", "不要转账、借钱或跟着投资。", "第一次见面选白天的公共场所，把行程告诉一位朋友，自己往返。"}},
}

func buildAction(category, name string, terms, got map[string]any, loc *time.Location, myItem string) string {
	if name == "" {
		name = "对方"
	}
	switch category {
	case "meal":
		split := map[string]string{"aa": "AA 制", "host": "由你请客", "guest": "由对方请客"}
		what := "吃饭"
		if c, ok := terms["cuisine"].([]string); ok && len(c) > 0 {
			what = "吃" + strings.Join(c, "、")
		}
		return fmt.Sprintf("你将与「%s」约定：%s在「%v」%s，共 %v 人，人均不超过 %s 元，%s。",
			name, fmtTime(terms["time"], loc), terms["venue"], what, terms["party"], yuan(terms["budget"]), split[fmt.Sprint(terms["split"])])
	case "trade":
		item, _ := got["item"].(string)
		if item == "" {
			item = myItem
		}
		when := "当面验货后付款"
		if terms["pay_when"] == "on_delivery" {
			when = "货到付款"
		}
		return fmt.Sprintf("你将与「%s」约定：%s在「%v」当面交易%s，价格 %s 元，%s。",
			name, fmtTime(terms["time"], loc), terms["spot"], item, yuan(terms["price"]), when)
	case "date":
		return fmt.Sprintf("你将与「%s」互加为 Hyphae 好友，之后你们可以直接聊天。对方会看到你的 Hyphae 昵称。", name)
	}
	return ""
}
func fmtTime(v any, loc *time.Location) string {
	t, ok := v.(int64)
	if !ok {
		return ""
	}
	if loc == nil {
		loc = time.UTC
	}
	return time.Unix(t, 0).In(loc).Format("1月2日 15:04")
}
func yuan(v any) string {
	n, ok := v.(int64)
	if !ok {
		n, ok = budgetHi(v) // a [lo,hi] budget term renders as its upper bound
		if !ok {
			return "0"
		}
	}
	if n%100 == 0 {
		return strconv.FormatInt(n/100, 10)
	}
	return strconv.FormatFloat(float64(n)/100, 'f', 2, 64)
}

var ErrStaleProposal = errors.New("intent2: proposal changed since the confirmation was shown")
var ErrMissingAck = errors.New("intent2: danger warnings not all acknowledged")
var ErrBlocked = errors.New("intent2: a block warning is present")
var ErrConfirmExpired = errors.New("intent2: confirmation expired")

func CheckAnswer(fc FinalConfirmation, a Answer, currentProposal string, now int64) error {
	if fc.Proposal != currentProposal || a.Proposal != fc.Proposal {
		return ErrStaleProposal
	}
	for _, w := range fc.Warnings {
		if w.Sev == "block" {
			return ErrBlocked
		}
	}
	acked := map[string]bool{}
	for _, c := range a.Ack {
		acked[c] = true
	}
	for _, code := range fc.MustAck {
		if !acked[code] {
			return ErrMissingAck
		}
	}
	if now > fc.ExpiresAt {
		return ErrConfirmExpired
	}
	return nil
}
