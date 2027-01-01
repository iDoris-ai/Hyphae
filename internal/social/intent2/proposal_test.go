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
	h.bad(pkA, t0+10, proposeCounter(p2.Envelope.ID, `"unset":["price","cur"]`), ErrVoid)
}

func TestConsecutiveProposalRejected(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	// A twice in a row: "not yet", B's counter of p1 may still make it a crossing A wins.
	h.bad(pkA, t0+10, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), ErrRejected)
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), Proposing)
	// B twice in a row can never apply: it would lose any crossing.
	h.bad(pkB, t0+10, proposeCounter(p2.Envelope.ID, `"set":{"price":3}`), ErrVoid)
}

// #453 F1: A's counter X of its own proposal P and B's counter Y of P end on
// X in every delivery order (P,X,Y: X waits, then wins the crossing once Y
// applies; P,Y,X: X wins the crossing at once), retrying "not yet" messages
// after each success as Replay does.
func TestSameSideCounterConvergesBothOrders(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	pm := parseMsg(t, 3, pkA, t0+2, proposeTerms(`{"price":1}`))
	x := parseMsg(t, 4, pkA, t0+3, proposeCounter(id(3), `"set":{"price":2}`))
	y := parseMsg(t, 5, pkB, t0+3, proposeCounter(id(3), `"set":{"price":3}`))
	permute([]Message{respondM, pm, x, y}, func(order []Message) {
		s := newSession(t)
		var wait []Message
		for _, m := range order {
			wait = append(wait, m)
			for progress := true; progress; {
				progress = false
				kept := wait[:0]
				for _, w := range wait {
					err := s.Apply(w, t0+10)
					switch {
					case err == nil:
						progress = true
					case errors.Is(err, ErrRejected):
						kept = append(kept, w)
					case w.Envelope.ID != id(5) || !errors.Is(err, ErrVoid):
						t.Fatalf("order %v: %s: %v", ids(order), w.Envelope.ID[62:], err)
					}
				}
				wait = kept
			}
		}
		got, terms, by, _ := s.CurrentProposal()
		if len(wait) != 0 || got != id(4) || by != 0 || !EqualValue(terms["price"], int64(2)) || s.propCount != [2]int{2, 0} {
			t.Fatalf("order %v: current %s by %d %v counts %v pending %d", ids(order), got[62:], by, terms, s.propCount, len(wait))
		}
	})
}

// #453 N1: B's second opening proposal L is void whether it arrives right
// after A's P (a losing crossing) or after B's counter Y of P (full terms
// once the chain moved on).
func TestStaleOpeningVoidBothOrders(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.bad(pkB, t0+10, proposeTerms(`{"price":9}`), ErrVoid)
	h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.bad(pkB, t0+10, proposeTerms(`{"price":9}`), ErrVoid)
	h.bad(pkA, t0+10, proposeTerms(`{"price":9}`), ErrVoid)
}

// A full-terms proposal past the opening is void even while its sender's
// accept stands (rule 4 would otherwise hold it as "not yet").
func TestStaleOpeningVoidWhileAccepted(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	y := h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(y.Envelope.ID)), Proposing)
	h.bad(pkB, t0+10, proposeTerms(`{"price":9}`), ErrVoid)
}

func TestProposalCap(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	// Alternate so no side proposes twice in a row: A,B,A,B,A,B -> both hit 3.
	p := h.ok(pkA, proposeTerms(`{"p":1}`), Proposing)                         // A1
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":2}`), Proposing)   // B1
	p = h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"p":3}`), Proposing)   // A2
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":4}`), Proposing)   // B2
	p = h.ok(pkA, proposeCounter(p.Envelope.ID, `"set":{"p":5}`), Proposing)   // A3
	p = h.ok(pkB, proposeCounter(p.Envelope.ID, `"set":{"p":6}`), Proposing)   // B3
	h.bad(pkA, t0+10, proposeCounter(p.Envelope.ID, `"set":{"p":7}`), ErrVoid) // A over cap
	h.bad(pkB, t0+10, proposeCounter(p.Envelope.ID, `"set":{"p":8}`), ErrVoid) // B over cap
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
	// Accepts pointing at B's void proposal are void on both replicas.
	for i, s := range []*Session{s1, s2} {
		m := parseMsg(t, 10+i, pkA, t0+3, acceptMsg(`,"proposal":`+q(propB.Envelope.ID)))
		if err := s.Apply(m, t0+3); !errors.Is(err, ErrVoid) {
			t.Fatalf("s%d: accept on void proposal: %v, want ErrVoid", i+1, err)
		}
	}
}

func TestCrossingCountersSameBase(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":100,"cur":"cny"}`), Proposing)
	// B counters P1 -> P2 becomes current (author B, predecessor P1).
	h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":200,"spot":"x"}`), Proposing)
	// A counters P1 as well (never saw P2): same predecessor as the current
	// proposal -> crossing, and A's proposal wins.
	p3 := h.ok(pkA, proposeCounter(p1.Envelope.ID, `"set":{"price":150}`), Proposing)
	id, terms, by, ok := h.s.CurrentProposal()
	if !ok || id != p3.Envelope.ID || by != 0 {
		t.Fatalf("current = %q by %d ok %v, want %q by 0", id, by, ok, p3.Envelope.ID)
	}
	if _, leaked := terms["spot"]; leaked || !EqualValue(terms["price"], int64(150)) || terms["cur"] != "cny" {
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
	h.bad(pkB, t0+10, acceptNoProp, ErrVoid)                             // card accept once a proposal exists
	h.bad(pkB, t0+10, acceptMsg(`,"proposal":`+q(id(999))), ErrRejected) // stale/unknown proposal
	// B counters P1 with P2; a stale accept of P1 is then rejected.
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.bad(pkA, t0+10, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), ErrVoid) // superseded
	// The proposer may accept its own proposal (rule 3).
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Proposing)
	h.bad(pkB, t0+10, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), ErrVoid) // once
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Matched)
	if got := h.s.MatchedProposal(); got != p2.Envelope.ID {
		t.Errorf("matched proposal = %q, want %q", got, p2.Envelope.ID)
	}
}

// #407 B2: a side whose accept stands may not propose; otherwise the other
// side's accept, already in flight, matches on one replica only.
func TestStandingAcceptBlocksPropose(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), Proposing)
	// On the current proposal it can never apply (rule 4): void, not queued.
	h.bad(pkB, t0+10, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), ErrVoid)
	// With a base not yet seen, a newer proposal may first void the accept.
	h.bad(pkB, t0+10, proposeCounter(id(77), `"set":{"price":2}`), ErrRejected)
	// Card accept stands too.
	h2 := newHarness(t)
	h2.ok(pkB, respond(), Responded)
	h2.ok(pkB, acceptNoProp, Responded)
	h2.bad(pkB, t0+10, proposeTerms(`{"price":2}`), ErrVoid)
	// A's accept, possibly already in flight, matches on every replica.
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), Matched)
}

func TestProposerOwnAcceptBlocksCounterUntilAnswered(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p1 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p1.Envelope.ID)), Proposing)
	p2 := h.ok(pkB, proposeCounter(p1.Envelope.ID, `"set":{"price":2}`), Proposing)
	h.ok(pkA, proposeCounter(p2.Envelope.ID, `"set":{"price":3}`), Proposing) // A's accept was cleared by P2
}

func TestAcceptRacingCounterConverges(t *testing.T) {
	// B accepted P, so B cannot counter (rule 4); A's accept of P then
	// matches in either delivery order.
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	p := parseMsg(t, 3, pkA, t0+2, proposeTerms(`{"price":1}`))
	accB := parseMsg(t, 4, pkB, t0+3, acceptMsg(`,"proposal":`+q(id(3))))
	accA := parseMsg(t, 5, pkA, t0+3, acceptMsg(`,"proposal":`+q(id(3))))
	for _, order := range [][]Message{{respondM, p, accB, accA}, {respondM, p, accA, accB}} {
		s := newSession(t)
		for _, m := range order {
			if err := s.Apply(m, t0+5); err != nil {
				t.Fatalf("apply %s: %v", m.Type, err)
			}
		}
		if s.State() != Matched || s.MatchedProposal() != p.Envelope.ID {
			t.Fatalf("state %d matched %q", s.State(), s.MatchedProposal())
		}
	}
}

func TestProposerAcceptThenOtherMatches(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p2 := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Matched)
	if got := h.s.MatchedProposal(); got != p2.Envelope.ID {
		t.Errorf("matched proposal = %q, want %q", got, p2.Envelope.ID)
	}
}

func TestConfirm(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.bad(pkA, t0+10, confirmNoProp, ErrRejected) // before Matched
	p := h.ok(pkA, proposeTerms(`{"price":1}`), Proposing)
	h.ok(pkB, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Proposing)
	h.ok(pkA, acceptMsg(`,"proposal":`+q(p.Envelope.ID)), Matched)
	h.bad(pkA, t0+10, ref("confirm", `,"proposal":`+q(id(999))), ErrVoid) // wrong proposal
	h.ok(pkA, ref("confirm", `,"proposal":`+q(p.Envelope.ID)), Matched)
	if !h.s.Confirmed(0) || h.s.Confirmed(1) {
		t.Error("confirmed flags wrong")
	}
	h.bad(pkA, t0+10, ref("confirm", `,"proposal":`+q(p.Envelope.ID)), ErrVoid) // once per side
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
	h2.bad(pkA, t0+10, reveal, ErrVoid) // once per side
	h2.ok(pkB, reveal, Confirmed)
	if r := h2.s.Revealed(0); r["contact"] != "wx" {
		t.Errorf("A revealed = %v", r)
	}
	if h2.s.State() != Confirmed {
		t.Errorf("reveal changed state to %d", h2.s.State())
	}
}

// Rule 10: valid_until is an accept deadline judged by the signed time, so
// every replica decides alike; the session does not expire and the lapsed
// proposal stays in the chain.
func TestValidUntilIsAcceptDeadline(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	p := h.ok(pkA, ref("propose", `,"terms":{"price":1},"valid_until":`+fmt.Sprint(t0+100)), Proposing)
	if got := h.s.StateAt(t0 + 1000); got != Proposing {
		t.Fatalf("StateAt past valid_until = %d, want Proposing", got)
	}
	// Signed after valid_until: void, whatever the local clock says.
	late := h.msg(pkB, t0+101, acceptMsg(`,"proposal":`+q(p.Envelope.ID)))
	if err := h.s.Apply(late, t0+101); !errors.Is(err, ErrVoid) {
		t.Fatalf("accept signed after valid_until: %v, want ErrVoid", err)
	}
	if err := h.s.Apply(late, t0+101); !errors.Is(err, ErrVoid) {
		t.Fatalf("replayed late accept: %v, want ErrVoid", err)
	}
	// Signed in time but observed late: still accepted.
	h2 := newLongHarness(t)
	h2.ok(pkB, respond(), Responded)
	p2 := h2.ok(pkA, ref("propose", `,"terms":{"price":1},"valid_until":`+fmt.Sprint(t0+100)), Proposing)
	h2.ok(pkA, acceptMsg(`,"proposal":`+q(p2.Envelope.ID)), Proposing)
	if err := h2.s.Apply(h2.msg(pkB, t0+100, acceptMsg(`,"proposal":`+q(p2.Envelope.ID))), t0+5000); err != nil || h2.s.State() != Matched {
		t.Fatalf("in-time accept observed late: %v, state %d", err, h2.s.State())
	}
	// valid_until bounds accepts only, not the Matched deadline (rule 9).
	if got := h2.s.StateAt(t0 + 5001); got != Matched {
		t.Fatalf("Matched past the proposal's valid_until: StateAt = %d", got)
	}
	// No bare card accept after a proposal existed (rule 2).
	h.bad(pkB, t0+200, acceptNoProp, ErrVoid)
	// The proposer may not counter itself, even after the lapse (a crossing
	// could still void its proposal); the other side may counter it.
	// "Not yet" for A: B's counter of the same base would make it a crossing A wins.
	h.bad(pkA, t0+101, proposeCounter(p.Envelope.ID, `"set":{"price":2}`), ErrRejected)
	m := h.msg(pkB, t0+101, proposeCounter(p.Envelope.ID, `"set":{"price":2}`))
	if err := h.s.Apply(m, t0+101); err != nil {
		t.Fatalf("counter of a lapsed proposal: %v", err)
	}
	if id, terms, by, _ := h.s.CurrentProposal(); id != m.Envelope.ID || by != 1 || !EqualValue(terms["price"], int64(2)) {
		t.Fatalf("current = %q by %d %v", id, by, terms)
	}
}

// #407 B1: a crossing opening that arrives after the winner lapsed is still
// void, and a later counter of the lapsed proposal applies on both replicas.
func TestLateCrossingAfterLapseConverges(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	pa := parseMsg(t, 3, pkA, t0+2, ref("propose", `,"terms":{"price":100},"valid_until":`+fmt.Sprint(t0+20)))
	pb := parseMsg(t, 4, pkB, t0+2, proposeTerms(`{"price":200}`))
	pb2 := parseMsg(t, 5, pkB, t0+40, proposeCounter(id(3), `"set":{"price":150}`))
	pb3 := parseMsg(t, 6, pkB, t0+41, proposeTerms(`{"price":160}`)) // fresh opening: crossing, void
	type step struct {
		m   Message
		now int64
	}
	replicas := map[string][]step{
		"A": {{respondM, t0 + 1}, {pa, t0 + 2}, {pb, t0 + 30}},
		"B": {{respondM, t0 + 1}, {pb, t0 + 2}, {pa, t0 + 3}},
	}
	var got []string
	for name, steps := range replicas {
		s := newSession(t)
		for _, st := range steps {
			_ = s.Apply(st.m, st.now) // pb is void on A, replaced on B
		}
		if err := s.Apply(pb, t0+45); !errors.Is(err, ErrVoid) {
			t.Fatalf("%s: replayed pb: %v, want ErrVoid", name, err)
		}
		if err := s.Apply(pb2, t0+45); err != nil {
			t.Fatalf("%s: counter of lapsed pa: %v", name, err)
		}
		if err := s.Apply(pb3, t0+46); err == nil {
			t.Fatalf("%s: fresh opening after a proposal applied", name)
		}
		id, _, by, _ := s.CurrentProposal()
		got = append(got, fmt.Sprint(id, by, s.Counts(0), s.Counts(1), s.propCount))
	}
	// pa (A: 1 message), respond + pb2 (B: 2); pb void everywhere.
	want := fmt.Sprint(pb2.Envelope.ID, 1, 1, 2, [2]int{1, 1})
	if got[0] != want || got[1] != want {
		t.Fatalf("replicas = %v, want both %s", got, want)
	}
}

// #407 N1: a voided proposal and the accept of it use no slot, in either order.
func TestCrossingVoidsOwnAcceptInBothOrders(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	pa := parseMsg(t, 3, pkA, t0+2, proposeTerms(`{"price":100}`))
	pb := parseMsg(t, 4, pkB, t0+2, proposeTerms(`{"price":200}`))
	accB := parseMsg(t, 5, pkB, t0+2, acceptMsg(`,"proposal":`+q(id(4))))
	var got []string
	for _, order := range [][]Message{{respondM, pa, pb, accB}, {respondM, pb, accB, pa}} {
		s := newSession(t)
		for _, m := range order {
			_ = s.Apply(m, t0+5)
		}
		for _, m := range []Message{pb, accB} {
			if err := s.Apply(m, t0+6); !errors.Is(err, ErrVoid) {
				t.Fatalf("replay %s: %v, want ErrVoid", m.Type, err)
			}
		}
		id, _, by, _ := s.CurrentProposal()
		got = append(got, fmt.Sprint(id, by, s.Counts(0), s.Counts(1), s.accepted, s.propCount))
	}
	// Only pa and B's respond count; pb and accB are void everywhere.
	want := fmt.Sprint(pa.Envelope.ID, 0, 1, 1, [2]bool{}, [2]int{1, 0})
	if got[0] != want || got[1] != want {
		t.Fatalf("replicas = %v, want both %s", got, want)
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

// Grok pre-review 1: the proposer's own accept crossing the other side's
// counter is void in both orders and uses no slot.
func TestSupersededAcceptVoidInBothOrders(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	p := parseMsg(t, 3, pkA, t0+2, proposeTerms(`{"price":1}`))
	accA := parseMsg(t, 4, pkA, t0+3, acceptMsg(`,"proposal":`+q(id(3))))
	c := parseMsg(t, 5, pkB, t0+3, proposeCounter(id(3), `"set":{"price":2}`))
	for _, order := range [][]Message{{respondM, p, accA, c}, {respondM, p, c, accA}} {
		s := newSession(t)
		for _, m := range order {
			_ = s.Apply(m, t0+20)
		}
		if err := s.Apply(accA, t0+21); !errors.Is(err, ErrVoid) {
			t.Fatalf("replayed accA: %v, want ErrVoid", err)
		}
		if id, _, _, _ := s.CurrentProposal(); id != c.Envelope.ID || s.Counts(0) != 1 || s.accepted != [2]bool{} {
			t.Fatalf("current %q, A count %d, accepted %v", id, s.Counts(0), s.accepted)
		}
	}
}

// Grok round 3: a disclose overtaken by the match still applies.
func TestDiscloseAppliesInMatched(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	accA := parseMsg(t, 3, pkA, t0+2, acceptNoProp)
	d := parseMsg(t, 4, pkA, t0+3, disclose(1, `"budget":1`))
	accB := parseMsg(t, 5, pkB, t0+4, acceptNoProp)
	for _, order := range [][]Message{{respondM, accA, d, accB}, {respondM, accB, accA, d}} {
		s := newSession(t)
		for _, m := range order {
			if err := s.Apply(m, t0+5); err != nil {
				t.Fatalf("apply %s: %v", m.Type, err)
			}
		}
		if s.State() != Matched || s.View(0)["budget"] != int64(1) || s.Counts(0) != 2 {
			t.Fatalf("state %d view %v count %d", s.State(), s.View(0), s.Counts(0))
		}
	}
}

// Grok round 3: the loser of a crossing cannot extend its chain by countering
// its own lapsed opening, so both replicas end on A's opening.
func TestCrossingLoserCannotCounterItself(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	ob := parseMsg(t, 3, pkB, t0+10, ref("propose", `,"terms":{"price":200},"valid_until":`+fmt.Sprint(t0+20)))
	oa := parseMsg(t, 4, pkA, t0+15, proposeTerms(`{"price":100}`))
	cb := parseMsg(t, 5, pkB, t0+30, proposeCounter(id(3), `"set":{"price":150}`))
	for _, order := range [][]Message{{respondM, oa, ob, cb}, {respondM, ob, cb, oa}} {
		s := newSession(t)
		for _, m := range order {
			_ = s.Apply(m, t0+40)
		}
		if id, _, by, _ := s.CurrentProposal(); id != oa.Envelope.ID || by != 0 || s.Counts(1) != 1 {
			t.Fatalf("current %q by %d, B count %d", id, by, s.Counts(1))
		}
	}
}

// Grok pre-review 2: a disclose and a proposal crossing leave the same state.
func TestDiscloseAndProposeCommute(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	d := parseMsg(t, 3, pkA, t0+2, disclose(1, ""))
	p := parseMsg(t, 4, pkB, t0+2, proposeTerms(`{"price":1}`))
	for _, order := range [][]Message{{respondM, d, p}, {respondM, p, d}} {
		s := newSession(t)
		for _, m := range order {
			if err := s.Apply(m, t0+5); err != nil {
				t.Fatalf("apply %s: %v", m.Type, err)
			}
		}
		if s.State() != Proposing {
			t.Fatalf("state %d, want Proposing", s.State())
		}
	}
}

// Grok round 4: a disclose buffered for its round and replayed after both
// confirmed still applies, so views and counts match.
func TestBufferedDiscloseAppliesAfterConfirmed(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	dB1 := parseMsg(t, 3, pkB, t0+2, disclose(1, `"loc":"x"`))
	dA1 := parseMsg(t, 4, pkA, t0+3, disclose(1, `"budget":1`))
	dA2 := parseMsg(t, 5, pkA, t0+4, disclose(2, `"note":"y"`))
	accB := parseMsg(t, 6, pkB, t0+5, acceptNoProp)
	accA := parseMsg(t, 7, pkA, t0+6, acceptNoProp)
	confB := parseMsg(t, 8, pkB, t0+7, confirmNoProp)
	confA := parseMsg(t, 9, pkA, t0+8, confirmNoProp)
	for _, order := range [][]Message{
		{respondM, dB1, dA1, dA2, accB, accA, confB, confA},
		{respondM, dA1, dA2, dB1, accB, accA, confB, confA, dA2}, // dA2 replayed last
	} {
		s := newSession(t)
		for _, m := range order {
			_ = s.Apply(m, t0+10)
		}
		if s.State() != Confirmed || s.View(0)["note"] != "y" || s.Counts(0) != 4 {
			t.Fatalf("state %d view %v count %d", s.State(), s.View(0), s.Counts(0))
		}
	}
}
