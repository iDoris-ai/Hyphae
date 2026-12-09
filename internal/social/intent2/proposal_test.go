package intent2

import (
	"errors"
	"fmt"
	"testing"
)

func TestProposeFullTerms(t *testing.T) {
	h := newHarness(t)
	h.bad(pkA, t0+10, proposeTerms(`{"price":1}`), ErrRejected) // before respond
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, proposeTerms(`{"price":420000,"cur":"cny"}`), Proposing)
	id, terms, by, ok := h.s.CurrentProposal()
	if !ok || id != p.Envelope.ID || by != 0 || !EqualValue(terms["price"], int64(420000)) || terms["cur"] != "cny" {
		t.Fatalf("current proposal = %q %v %d %v", id, terms, by, ok)
	}
	// Full terms while A's proposal exists crosses it and B loses: void.
	h.bad(pkB, t0+10, proposeTerms(`{"price":1}`), ErrVoid)
}

func TestCounterProposal(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":420000,"spot":"metro","cur":"cny"}`), Proposing)
	// Full terms while A's proposal exists crosses it and B loses: void.
	h.bad(pkB, t0+10, proposeTerms(`{"price":1}`), ErrVoid)
	// Counter must reference the current proposal.
	h.bad(pkB, t0+10, proposeCounter(id(999), `"set":{"price":1}`), ErrRejected)
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":410000},"unset":["spot"]`), Proposing)
	id, terms, by, ok := h.s.CurrentProposal()
	if !ok || id != p2.Envelope.ID || by != 1 {
		t.Fatalf("current = %q by %d ok %v", id, by, ok)
	}
	if !EqualValue(terms["price"], int64(410000)) || terms["cur"] != "cny" {
		t.Errorf("terms after set: %v", terms)
	}
	if _, gone := terms["spot"]; gone {
		t.Errorf("spot not unset: %v", terms)
	}
	// Unsetting everything is rejected: terms must keep 1..16 keys.
	h.bad(pkA, t0+10, proposeCounter(p2.Envelope.ID, `"unset":["price","cur"]`), ErrRejected)
}

func TestConsecutiveProposalRejected(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.bad(pkA, t0+10, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), ErrRejected) // same side twice in a row
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.bad(pkB, t0+10, proposeCounter(p2.Envelope.ID, `"set":{"price":3}`), ErrRejected)
}

func TestProposalCap(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	// Alternate so no side proposes twice in a row: A,B,A,B,A,B -> both hit 3.
	p := h.ok(pkA, proposeTerms(`{"p":1}`), Proposing)                             // A1
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":2}`), Proposing)       // B1
	p = h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"p":3}`), Proposing)       // A2
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":4}`), Proposing)       // B2
	p = h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"p":5}`), Proposing)       // A3
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":6}`), Proposing)       // B3
	h.bad(pkA, t0+10, proposeCounter(p.Envelope.ID, `"set":{"p":7}`), ErrRejected) // A over cap
	h.bad(pkB, t0+10, proposeCounter(p.Envelope.ID, `"set":{"p":8}`), ErrRejected) // B over cap
}

func TestCrossingFirstProposalsBothOrders(t *testing.T) {
	// A and B each send a full-terms proposal without having seen the other's.
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	propA := parseMsg(t, 3, pkA, t0+2, proposeTerms(`{"price":100,"cur":"cny"}`))
	propB := parseMsg(t, 4, pkB, t0+2, proposeTerms(`{"price":200,"cur":"cny"}`))

	// Replica 1 delivers A's proposal first: B's crossing proposal is void.
	s1 := newSession(t)
	for _, m := range []Message{respondM, propA} {
		if err := s1.Apply(m, m.Envelope.CreatedAt); err != nil {
			t.Fatalf("s1 apply %s: %v", m.Envelope.ID, err)
		}
	}
	if err := s1.Apply(propB, propB.Envelope.CreatedAt); !errors.Is(err, ErrVoid) {
		t.Fatalf("s1: B's crossing proposal: %v, want ErrVoid", err)
	}
	if err := s1.Apply(propB, propB.Envelope.CreatedAt); !errors.Is(err, ErrVoid) {
		t.Fatalf("s1: replayed void proposal: %v, want ErrVoid", err)
	}
	// Replica 2 delivers B's proposal first: A's crossing proposal replaces it.
	s2 := newSession(t)
	if err := s2.Apply(respondM, respondM.Envelope.CreatedAt); err != nil {
		t.Fatal(err)
	}
	if err := s2.Apply(propB, propB.Envelope.CreatedAt); err != nil {
		t.Fatalf("s2 apply B's proposal: %v", err)
	}
	if err := s2.Apply(propA, propA.Envelope.CreatedAt); err != nil {
		t.Fatalf("s2 apply A's crossing proposal: %v", err)
	}
	// Both replicas converge on A's proposal; B's void proposal counted nowhere.
	id1, terms1, by1, ok1 := s1.CurrentProposal()
	id2, terms2, by2, ok2 := s2.CurrentProposal()
	if !ok1 || !ok2 || id1 != propA.Envelope.ID || id2 != propA.Envelope.ID || by1 != 0 || by2 != 0 {
		t.Fatalf("current proposals: s1 %q by %d, s2 %q by %d", id1, by1, id2, by2)
	}
	if !EqualValue(terms1["price"], int64(100)) || !EqualValue(terms2["price"], int64(100)) || terms1["cur"] != "cny" {
		t.Fatalf("terms: s1 %v, s2 %v", terms1, terms2)
	}
	if s1.propCount != s2.propCount || s1.propCount != [2]int{1, 0} {
		t.Fatalf("proposal counts: s1 %v, s2 %v, want [1 0]", s1.propCount, s2.propCount)
	}
	// Accepts pointing at B's void proposal are rejected on both replicas.
	for i, s := range []*Session{s1, s2} {
		m := parseMsg(t, 10+i, pkA, t0+3, acceptMsg(`,"proposal":`+q(propB.Envelope.ID)))
		if err := s.Apply(m, t0+3); !errors.Is(err, ErrRejected) {
			t.Fatalf("s%d: accept on void proposal: %v, want ErrRejected", i+1, err)
		}
	}
}

func TestCrossingCountersSameBase(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":100,"cur":"cny"}`), Proposing)
	// B counters P1 -> P2 becomes current (author B, predecessor P1).
	h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":200}`), Proposing)
	// A counters P1 as well (never saw P2): same predecessor as the current
	// proposal -> crossing, and A's proposal wins.
	p3 := h.ok(pkA, proposeCounter(p1.Envelope.ID, `"set":{"price":150}`), Proposing)
	id, terms, by, ok := h.s.CurrentProposal()
	if !ok || id != p3.Envelope.ID || by != 0 {
		t.Fatalf("current = %q by %d ok %v, want %q by 0", id, by, ok, p3.Envelope.ID)
	}
	if !EqualValue(terms["price"], int64(150)) || terms["cur"] != "cny" {
		t.Fatalf("crossing counter resolved against the shared base: %v", terms)
	}
	// B's replaced proposal was refunded: counts are A=2 (P1, P3), B=0.
	if h.s.propCount != [2]int{2, 0} {
		t.Fatalf("proposal counts = %v, want [2 0]", h.s.propCount)
	}
	// B countering the shared base again is crossing with B losing: void,
	// rejected and not counted.
	h.bad(pkB, t0+10, proposeCounter(p1.Envelope.ID, `"set":{"price":300}`), ErrVoid)
	if h.s.propCount != [2]int{2, 0} {
		t.Fatalf("void crossing counted: %v", h.s.propCount)
	}
	if cid, _, _, _ := h.s.CurrentProposal(); cid != p3.Envelope.ID {
		t.Fatalf("current = %q, want %q", cid, p3.Envelope.ID)
	}
}

func TestAcceptProposalAndStale(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.bad(pkB, t0+10, acceptNoProp, ErrRejected)                         // proposal exists: must reference it
	h.bad(pkB, t0+10, acceptMsg(`,"proposal":`+q(id(999))), ErrRejected) // stale/unknown proposal
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), Proposing)    // B accepts
	// B counters: the new proposal voids B's accept; B's stale accept is rejected.
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.bad(pkB, t0+10, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), ErrRejected)
	// The proposer may accept its own proposal.
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Matched)
	if got := h.s.MatchedProposal(); got != p2.Envelope.ID {
		t.Errorf("matched proposal = %q, want %q", got, p2.Envelope.ID)
	}
}

func TestDiscloseFrozenAfterAccept(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Proposing)
	h.bad(pkA, t0+10, disclose(1, ""), ErrRejected) // current proposal has an accept
	// B counters: the new proposal voids the accept; disclosure works again.
	h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.ok(pkA, disclose(1, `"x":1`), Disclosing)
}

func TestConfirm(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.bad(pkA, t0+10, confirmNoProp, ErrRejected) // before Matched
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Proposing)
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Matched)
	h.bad(pkA, t0+10, ref("confirm", `,"proposal":`+q(id(999))), ErrRejected) // wrong proposal
	h.ok(pkA, ref("confirm", `,"proposal":`+q(p.Envelope.ID)), Matched)
	if !h.s.Confirmed(0) || h.s.Confirmed(1) {
		t.Error("confirmed flags wrong")
	}
	h.bad(pkA, t0+10, ref("confirm", `,"proposal":`+q(p.Envelope.ID)), ErrRejected) // once per side
	h.ok(pkB, ref("confirm", `,"proposal":`+q(p.Envelope.ID)), Confirmed)
	// Reveal only after Confirmed.
	h2 := newHarness(t)
	h2.ok(pkB, respond(), Responded)
	h2.ok(pkB, acceptNoProp, Responded)
	h2.ok(pkA, acceptNoProp, Matched)
	h2.bad(pkA, t0+10, reveal, ErrRejected)
	h2.ok(pkA, confirmNoProp, Matched)
	h2.ok(pkB, confirmNoProp, Confirmed)
	h2.ok(pkA, reveal, Confirmed)
	h2.bad(pkA, t0+10, reveal, ErrRejected) // once per side
	h2.ok(pkB, reveal, Confirmed)
	if r := h2.s.Revealed(0); r["contact"] != "wx" {
		t.Errorf("A revealed = %v", r)
	}
	if h2.s.State() != Confirmed {
		t.Errorf("reveal changed state to %d", h2.s.State())
	}
}

func TestLapsedValidUntilVoidsOnlyProposal(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, ref("propose", `,"terms":{"price":1},"valid_until":`+fmt.Sprint(t0+100)), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Proposing)
	// Rule 10: past valid_until the session does NOT expire...
	if got := h.s.StateAt(t0 + 100); got != Proposing {
		t.Fatalf("StateAt at valid_until = %d, want Proposing", got)
	}
	if got := h.s.StateAt(t0 + 101); got != Proposing {
		t.Fatalf("StateAt past valid_until = %d, want Proposing (rule 10)", got)
	}
	// ...the proposal is voided lazily on the next Apply, accepts with it.
	h.bad(pkA, t0+101, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), ErrRejected)
	if _, _, _, ok := h.s.CurrentProposal(); ok {
		t.Fatal("lapsed proposal still current after Apply")
	}
	if h.s.State() != Proposing {
		t.Fatalf("state = %d, want Proposing (session must not expire for a lapsed proposal)", h.s.State())
	}
	// Either side can propose full terms again.
	m := h.msg(pkB, t0+101, proposeTerms(`{"price":2}`))
	if err := h.s.Apply(m, t0+101); err != nil {
		t.Fatalf("full terms after lapse: %v", err)
	}
	id, terms, by, ok := h.s.CurrentProposal()
	if !ok || id != m.Envelope.ID || by != 1 || !EqualValue(terms["price"], int64(2)) {
		t.Fatalf("current after re-propose = %q %v by %d ok %v", id, terms, by, ok)
	}
	if h.s.State() != Proposing {
		t.Fatalf("state = %d, want Proposing", h.s.State())
	}
}

func TestRedeliveryIsIdempotent(t *testing.T) {
	h := newHarness(t)
	intent, _ := Parse(env(1, pkA, t0, intentBody(nil)))
	if err := h.s.apply(intent); err != nil || h.s.State() != Open {
		t.Fatalf("intent redelivered: %v", err)
	}
	r := h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	a := h.ok(pkB, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Proposing)
	for i := 0; i < 2; i++ {
		for _, m := range []Message{r, p, a} {
			if err := h.s.apply(m); err != nil {
				t.Fatalf("redelivery: %v", err)
			}
		}
	}
	if h.s.State() != Proposing || h.s.Counts(0) != 1 || h.s.Counts(1) != 2 {
		t.Fatalf("redelivery changed state: %d counts %d/%d", h.s.State(), h.s.Counts(0), h.s.Counts(1))
	}
	last := h.ok(pkA, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Matched)
	if err := h.s.apply(last); err != nil {
		t.Fatalf("redelivery after Matched: %v", err)
	}
	// A rejected event is not remembered: it is rejected again.
	h2 := newHarness(t)
	bad := h2.msg(pkB, t0+10, acceptNoProp)
	for i := 0; i < 2; i++ {
		if err := h2.s.apply(bad); !errors.Is(err, ErrRejected) {
			t.Fatal("rejected event accepted on redelivery")
		}
	}
}
