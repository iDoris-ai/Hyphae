package intent2

import (
	"errors"
	"fmt"
	"testing"
)

// tradeHarness: A publishes a trade sell card (price 4500, meet); B is the peer.
func tradeHarness(t *testing.T) *harness {
	t.Helper()
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{"category": `"trade"`, "role": `"sell"`,
		"offer": `{"item":"MacBook","cat":"laptop","price":450000,"cur":"cny","method":["meet"]}`})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, s: s, n: 1}
}

// Terms must be term-usable dictionary keys with valid term values (02).
func TestProposeTermsCheckedAgainstDictionary(t *testing.T) {
	h := tradeHarness(t)
	h.ok(pkB, respond2(`"inspect":true`), Responded)
	for _, terms := range []string{
		`{"price":420000,"color":"red"}`, // unknown key
		`{"price":420000,"item":"x"}`,    // offer-only, not a term
		`{"contact":"wx"}`,               // reveal-only
		`{"method":"pickup"}`,            // not in the enum
		`{"method":["meet"]}`,            // a term picks one method
		`{"price":"420000"}`,             // wrong type
	} {
		h.bad(pkB, t0+10, proposeTerms(terms), ErrVoid)
	}
	p := h.ok(pkB, proposeTerms(`{"price":420000,"cur":"cny","method":"meet","spot":"metro exit 9"}`), Proposing)
	h.bad(pkA, t0+10, proposeCounter(p.Envelope.ID, `"set":{"defects":"none"}`), ErrVoid)
	h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"price":440000}`), Proposing)

	// A meal budget term is a single cap, not the offer's range.
	m, _ := Parse(env(1, pkA, t0, intentBody(nil)))
	s, _ := NewSession(m, pkB, t0)
	hm := &harness{t: t, s: s, n: 1}
	hm.ok(pkB, respond2(`"cuisine":["hotpot"]`), Responded)
	hm.bad(pkA, t0+10, proposeTerms(`{"budget":[0,15000]}`), ErrVoid)
	hm.ok(pkA, proposeTerms(`{"budget":15000,"party":3}`), Proposing)
}

// Disclosed fields: known, not sensitive, not reveal-only, valid values; the
// whole message is void otherwise and nothing of it reaches the view.
func TestDisclosedFieldsCheckedAgainstDictionary(t *testing.T) {
	h := tradeHarness(t)
	h.bad(pkB, t0+10, respond2(`"k":"v"`), ErrVoid)
	h.bad(pkB, t0+10, respond2(`"inspect":true,"contact":"wx"`), ErrVoid)
	h.ok(pkB, respond2(`"inspect":true`), Responded)
	h.bad(pkA, t0+10, disclose(1, `"cond":"broken"`), ErrVoid)
	h.bad(pkA, t0+10, disclose(1, `"cond":"good","ship_addr":"x"`), ErrVoid)
	if _, ok := h.s.View(0)["cond"]; ok {
		t.Fatal("a void disclose reached the view")
	}
	h.ok(pkA, disclose(1, `"cond":"good","defects":"scratch"`), Disclosing)
	if v := h.s.View(0); v["cond"] != "good" || v["defects"] != "scratch" {
		t.Fatalf("A view: %v", v)
	}
	// date: a sensitive key never goes on the wire.
	m, _ := Parse(env(1, pkA, t0, intentBody(map[string]string{"category": `"date"`, "offer": `{"seek":"friend"}`})))
	s, _ := NewSession(m, pkB, t0)
	hd := &harness{t: t, s: s, n: 1}
	hd.bad(pkB, t0+10, respond2(`"religion":"x"`), ErrVoid)
	hd.ok(pkB, respond2(`"gender":"f","age_band":"30_34"`), Responded)
}

// #453 N6: ask keys go through CheckAsk too; an unknown, sensitive or
// reveal-only ask voids the whole message.
func TestAskCheckedAgainstDictionary(t *testing.T) {
	h := tradeHarness(t)
	h.bad(pkB, t0+10, ref("respond", `,"fields":{"inspect":true},"ask":["color"],"via":"agent"`), ErrVoid)
	h.ok(pkB, ref("respond", `,"fields":{"inspect":true},"ask":["cond"],"via":"agent"`), Responded)
	h.bad(pkA, t0+10, ref("disclose", `,"round":1,"fields":{"cond":"good"},"ask":["color"]`), ErrVoid)
	h.bad(pkA, t0+10, ref("disclose", `,"round":1,"fields":{"cond":"good"},"ask":["contact"]`), ErrVoid)
	if _, ok := h.s.View(0)["cond"]; ok {
		t.Fatal("a void disclose reached the view")
	}
	h.ok(pkA, ref("disclose", `,"round":1,"fields":{"cond":"good"},"ask":["inspect"]`), Disclosing)
}

func respond2(fields string) string {
	return ref("respond", `,"fields":{`+fields+`},"via":"agent"`)
}

// Both replicas share the Matched deadline whatever their local clocks, and a
// confirm signed after it is void on every replica in every delivery order.
func TestMatchedDeadlineSharedAndSignedConfirm(t *testing.T) {
	acceptB := parseMsg(t, 3, pkB, t0+10, acceptNoProp)
	acceptA := parseMsg(t, 4, pkA, t0+20, acceptNoProp)
	deadline := int64(t0 + 20 + matchedTTL)
	msgs := []Message{
		parseMsg(t, 2, pkB, t0+5, respond()), acceptB, acceptA,
		parseMsg(t, 5, pkA, deadline, confirmNoProp),   // in time
		parseMsg(t, 6, pkB, deadline+1, confirmNoProp), // signed after the deadline
	}
	// Local observation times differ by hours: the deadline does not.
	for _, obs := range []int64{t0 + 30, t0 + 5*3600} {
		s := newLongSession(t)
		for _, m := range msgs[:3] {
			if err := s.Apply(m, obs); err != nil {
				t.Fatal(err)
			}
		}
		if s.State() != Matched || s.Deadline() != deadline {
			t.Fatalf("observed at %d: state %d deadline %d, want %d", obs, s.State(), s.Deadline(), deadline)
		}
	}
	permute(msgs, func(order []Message) {
		s := newLongSession(t)
		var wait []Message
		for _, m := range order {
			wait = append(wait, m)
			for progress := true; progress; { // retry "not yet" messages after each success
				progress = false
				kept := wait[:0]
				for _, w := range wait {
					err := s.Apply(w, deadline) // the last second before expiry
					switch {
					case err == nil:
						progress = true
					case errors.Is(err, ErrRejected):
						kept = append(kept, w)
					case w.Envelope.ID != id(6) || !errors.Is(err, ErrVoid):
						t.Fatalf("order %v: %s: %v", ids(order), w.Envelope.ID[62:], err)
					}
				}
				wait = kept
			}
		}
		if len(wait) != 0 || s.State() != Matched || !s.Confirmed(0) || s.Confirmed(1) || s.Counts(1) != 2 {
			t.Fatalf("order %v: state %d confirmed %v/%v pending %d", ids(order), s.State(), s.Confirmed(0), s.Confirmed(1), len(wait))
		}
	})
}

// A confirm signed by the deadline but delivered after it still applies, so a
// side that confirmed in time is never left Confirmed on one replica only;
// meanwhile StateAt reports Expired and other late messages are refused.
func TestInTimeConfirmAppliesLate(t *testing.T) {
	h := newLongHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched) // both signed t0+10
	deadline := h.s.Deadline()
	if err := h.s.Apply(h.msg(pkA, deadline-100, confirmNoProp), deadline-100); err != nil {
		t.Fatal(err)
	}
	late := deadline + 30
	if h.s.StateAt(late) != Expired {
		t.Fatal("StateAt past the deadline must be Expired")
	}
	if err := h.s.Apply(h.msg(pkB, late, declineMsg(`,"code":"timeout"`)), late); !errors.Is(err, ErrExpired) || h.s.State() != Matched {
		t.Fatalf("late decline: %v, state %d", err, h.s.State())
	}
	// A's reveal (sent once A saw Confirmed) and a disclose that both arrive
	// before B's late confirm wait instead of being dropped (rules 5, 9).
	rev := h.msg(pkA, deadline-40, reveal)
	if err := h.s.Apply(rev, late); !errors.Is(err, ErrRejected) {
		t.Fatalf("reveal before Confirmed past the deadline: %v", err)
	}
	if err := h.s.Apply(h.msg(pkA, deadline-90, disclose(1, "")), late); err != nil {
		t.Fatalf("disclose in Matched past the deadline: %v", err)
	}
	if err := h.s.Apply(h.msg(pkB, deadline-50, confirmNoProp), late); err != nil || h.s.State() != Confirmed {
		t.Fatalf("in-time confirm delivered late: %v, state %d", err, h.s.State())
	}
	if err := h.s.Apply(rev, late); err != nil || h.s.Revealed(0)["contact"] != "wx" {
		t.Fatalf("waiting reveal: %v %v", err, h.s.Revealed(0))
	}
	// Propose in Matched can never apply: void.
	h2 := newHarness(t)
	h2.ok(pkB, respond(), Responded)
	h2.ok(pkB, acceptNoProp, Responded)
	h2.ok(pkA, acceptNoProp, Matched)
	h2.bad(pkA, t0+10, proposeTerms(`{"price":1}`), ErrVoid)
}

func newLongSession(t *testing.T) *Session { return newLongHarness(t).s }

func permute(ms []Message, f func([]Message)) {
	var rec func(int)
	rec = func(k int) {
		if k == len(ms) {
			f(append([]Message(nil), ms...))
			return
		}
		for i := k; i < len(ms); i++ {
			ms[k], ms[i] = ms[i], ms[k]
			rec(k + 1)
			ms[k], ms[i] = ms[i], ms[k]
		}
	}
	rec(0)
}

func ids(ms []Message) string {
	out := ""
	for _, m := range ms {
		out += fmt.Sprint(m.Envelope.ID[63:], " ")
	}
	return out
}

// Deadline and CardOffer; the no-proposal confirmation shows the card's terms,
// not A's view after a later disclosure.
func TestDeadlineAndCardOffer(t *testing.T) {
	h := tradeHarness(t)
	if h.s.Deadline() != expires {
		t.Fatalf("Deadline = %d, want expires_at", h.s.Deadline())
	}
	h.ok(pkB, respond2(`"inspect":true`), Responded)
	h.ok(pkA, disclose(1, `"price":400000`), Disclosing) // A's view changes price
	if p := h.s.CardOffer()["price"]; p != int64(450000) {
		t.Fatalf("CardOffer price = %v", p)
	}
	h.s.CardOffer()["price"] = int64(1) // a copy
	fc := BuildConfirmation(confirmInput(h.s, nil))
	if fc.Proposal != "" || fc.Terms["price"] != int64(450000) {
		t.Fatalf("no-proposal terms not from the card: %v", fc.Terms)
	}
	h.ok(pkB, acceptNoProp, Disclosing)
	h.ok(pkA, acceptNoProp, Matched) // both signed t0+10
	if d := h.s.Deadline(); d != min(expires, t0+10+matchedTTL) {
		t.Fatalf("Matched Deadline = %d", d)
	}
	if fc := BuildConfirmation(confirmInput(h.s, nil)); fc.ExpiresAt != h.s.Deadline() {
		t.Fatalf("confirmation ExpiresAt %d != Deadline %d", fc.ExpiresAt, h.s.Deadline())
	}
}
