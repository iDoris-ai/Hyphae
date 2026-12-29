package intent2

import "testing"

// confirmed drives h to Confirmed with no proposal.
func (h *harness) confirmed() {
	h.t.Helper()
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched)
	h.ok(pkA, confirmNoProp, Matched)
	h.ok(pkB, confirmNoProp, Confirmed)
}

// #406 B1: reveal has no deadline once Confirmed; a late one must not expire
// the session and strand the side that already revealed.
func TestRevealAfterDeadlineKeepsConfirmed(t *testing.T) {
	h := newHarness(t)
	h.confirmed()
	if err := h.s.Apply(h.msg(pkA, expires-10, reveal), expires-10); err != nil {
		t.Fatal(err)
	}
	if err := h.s.Apply(h.msg(pkB, expires-5, reveal), expires+1); err != nil {
		t.Fatalf("late-observed reveal: %v", err)
	}
	// Signed after expires_at too: still accepted, reveal has no deadline.
	h2 := newHarness(t)
	h2.confirmed()
	if err := h2.s.Apply(h2.msg(pkB, expires+50, reveal), expires+60); err != nil {
		t.Fatalf("reveal signed after expires_at: %v", err)
	}
	if h.s.State() != Confirmed || h.s.StateAt(expires+1000) != Confirmed {
		t.Fatalf("state %d, want Confirmed", h.s.State())
	}
	if h.s.Revealed(0)["contact"] != "wx" || h.s.Revealed(1)["contact"] != "wx" {
		t.Fatalf("revealed %v / %v", h.s.Revealed(0), h.s.Revealed(1))
	}
}

func TestRevealOncePerSide(t *testing.T) {
	h := newHarness(t)
	h.confirmed()
	h.ok(pkA, reveal, Confirmed)
	h.bad(pkA, t0+10, ref("reveal", `,"fields":{"contact":"other"}`), ErrRejected)
	if got := h.s.Revealed(0)["contact"]; got != "wx" {
		t.Fatalf("second reveal overwrote the first: %v", got)
	}
}

func TestConfirmOncePerSide(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched)
	h.ok(pkA, confirmNoProp, Matched)
	h.bad(pkA, t0+10, confirmNoProp, ErrRejected)
}

// Grok pre-review: a disclose crossing the other side's accept applies in
// both orders (rule 5 no longer freezes disclosure).
func TestDiscloseCrossingAcceptCommutes(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	accB := parseMsg(t, 3, pkB, t0+3, acceptNoProp)
	d := parseMsg(t, 4, pkA, t0+3, disclose(1, `"budget":1`))
	for _, order := range [][]Message{{respondM, accB, d}, {respondM, d, accB}} {
		s := newSession(t)
		for _, m := range order {
			if err := s.Apply(m, t0+5); err != nil {
				t.Fatalf("apply %s: %v", m.Type, err)
			}
		}
		if s.View(0)["budget"] != int64(1) || s.Counts(0) != 1 || !s.accepted[1] || s.State() != Disclosing {
			t.Fatalf("view %v counts %d accepted %v state %d", s.View(0), s.Counts(0), s.accepted, s.State())
		}
	}
}

// Grok pre-review: a side that confirmed cannot decline or withdraw, so the
// other side's confirm decides Confirmed in every order.
func TestConfirmedSideCannotBackOut(t *testing.T) {
	respondM := parseMsg(t, 2, pkB, t0+1, respond())
	accB := parseMsg(t, 3, pkB, t0+2, acceptNoProp)
	accA := parseMsg(t, 4, pkA, t0+3, acceptNoProp)
	confA := parseMsg(t, 5, pkA, t0+10, confirmNoProp)
	confB := parseMsg(t, 6, pkB, t0+10, confirmNoProp)
	for _, cancel := range []string{declineMsg(`,"code":"human"`), withdraw} {
		back := parseMsg(t, 7, pkA, t0+11, cancel)
		for _, order := range [][]Message{{confA, confB, back}, {confA, back, confB}} {
			s := newSession(t)
			for _, m := range append([]Message{respondM, accB, accA}, order...) {
				_ = s.Apply(m, t0+20)
			}
			if s.State() != Confirmed {
				t.Fatalf("%s: state %d, want Confirmed", back.Type, s.State())
			}
		}
	}
	// The side that has not confirmed may still decline.
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched)
	h.ok(pkA, confirmNoProp, Matched)
	h.bad(pkA, t0+10, declineMsg(`,"code":"human"`), ErrRejected)
	h.ok(pkB, declineMsg(`,"code":"human"`), Declined)
}

// §3.4: redelivering an applied event is a no-op, not an error.
func TestRedeliveryIsNoop(t *testing.T) {
	h := newHarness(t)
	m := h.ok(pkB, respond(), Responded)
	if err := h.s.apply(m); err != nil {
		t.Fatalf("redelivery: %v", err)
	}
	if c := h.s.Counts(1); c != 1 {
		t.Fatalf("count = %d after redelivery, want 1", c)
	}
}

// The 48h Matched window starts at the later signed created_at of the two
// accepts, not at the local observation: both replicas share one deadline.
func TestMatchedAtUsesSignedAccepts(t *testing.T) {
	h := newLongHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded) // signed t0+10
	now := int64(t0 + 1000)
	if err := h.s.Apply(h.msg(pkA, t0+20, acceptNoProp), now); err != nil || h.s.State() != Matched {
		t.Fatalf("accept: %v, %d", err, h.s.State())
	}
	if d := h.s.Deadline(); d != t0+20+matchedTTL {
		t.Fatalf("Deadline = %d, want later accept + 48h = %d", d, t0+20+matchedTTL)
	}
	if got := h.s.StateAt(t0 + 20 + matchedTTL + 1); got != Expired {
		t.Fatalf("StateAt(accept+48h+1) = %d, want Expired", got)
	}
}

// Closing messages are exempt from the cap (01 §3.5).
func TestClosingMessagesExemptFromCap(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.s.counts[0] = MaxMessages // white-box
	h.ok(pkA, withdraw, Withdrawn)

	h = newHarness(t)
	h.confirmed()
	h.s.counts[1] = MaxMessages
	h.ok(pkB, reveal, Confirmed)
}

func TestViewAndRevealedAreDeepCopies(t *testing.T) {
	h := newHarness(t)
	m := h.ok(pkB, ref("respond", `,"fields":{"tags":["a","b"]},"via":"agent"`), Responded)
	m.Body.(*Respond).Fields["tags"].([]string)[1] = "y" // caller reuses the message
	if got := h.s.View(1)["tags"].([]string)[1]; got != "b" {
		t.Fatalf("session aliases the message's slice: %q", got)
	}
	v := h.s.View(1)
	v["tags"].([]string)[0] = "x"
	if got := h.s.View(1)["tags"].([]string)[0]; got != "a" {
		t.Fatalf("View leaked internal slice: %q", got)
	}
}

func TestProposalTermsAreDeepCopies(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	m := h.ok(pkB, proposeTerms(`{"slots":[1,2]}`), Proposing)
	m.Body.(*Propose).Terms["slots"].([]int64)[0] = 9
	_, terms, _, _ := h.s.CurrentProposal()
	terms["slots"].([]int64)[1] = 9
	if _, got, _, _ := h.s.CurrentProposal(); got["slots"].([]int64)[0] != 1 || got["slots"].([]int64)[1] != 2 {
		t.Fatalf("proposal terms aliased: %v", got["slots"])
	}
}
