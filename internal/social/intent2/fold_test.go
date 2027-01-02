package intent2

import (
	"fmt"
	"reflect"
	"testing"
)

// longIntent is a "lab" intent that lives 30 days, so the 48h Matched
// deadline falls before expires_at.
func longIntent(t *testing.T) Message {
	t.Helper()
	return parseMsg(t, 1, pkA, t0, intentBody(map[string]string{
		"category": `"lab"`, "offer": `{"price":450000}`, "expires_at": fmt.Sprint(t0 + MaxLifetime),
	}))
}

var foldIntent Message

func fold(t *testing.T, msgs []Message, now int64) *Session {
	t.Helper()
	if foldIntent.Body == nil {
		foldIntent = longIntent(t)
	}
	s, err := Fold(foldIntent, pkB, msgs, now)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func propRef(n int) string { return `,"proposal":` + q(id(n)) }

type flow struct {
	name   string
	honest bool // every message is one an honest client could send
	msgs   []Message
	want   State
}

func flows(t *testing.T) []flow {
	m := func(n int, who string, at int64, c string) Message { return parseMsg(t, n, who, t0+at, c) }
	T := int64(10) // the later accept in the duplicate-accept flow
	return []flow{
		{"card accept, disclose, confirm, reveal", true, []Message{
			m(2, pkB, 1, respond()), m(3, pkB, 1, acceptNoProp), m(4, pkA, 2, disclose(1, "")),
			m(5, pkA, 3, acceptNoProp), m(6, pkA, 4, confirmNoProp), m(7, pkB, 4, confirmNoProp),
			m(8, pkA, 5, reveal),
		}, Confirmed},
		{"propose, counter, accept, confirm", true, []Message{
			m(2, pkB, 1, respond()), m(3, pkA, 2, proposeTerms(`{"price":1}`)),
			m(4, pkB, 3, proposeCounter(id(3), `"set":{"price":2}`)), m(5, pkA, 4, acceptMsg(propRef(4))),
			m(6, pkB, 4, acceptMsg(propRef(4))), m(7, pkB, 5, ref("confirm", propRef(4))),
			m(8, pkA, 6, ref("confirm", propRef(4))),
		}, Confirmed},
		// Signed times run against causality by a few seconds (B's clock is
		// ahead): "not yet" messages wait for what they answer.
		{"skewed clocks", true, []Message{
			m(2, pkB, 5, respond()), m(3, pkA, 4, disclose(1, "")), m(4, pkB, 6, disclose(1, "")),
			m(5, pkB, 6, acceptNoProp), m(6, pkA, 5, acceptNoProp), m(7, pkB, 7, confirmNoProp),
			m(8, pkA, 6, confirmNoProp),
		}, Confirmed},
		{"crossing proposals, decline against a confirm", true, []Message{
			m(2, pkB, 1, respond()), m(3, pkB, 2, proposeTerms(`{"price":2}`)),
			m(4, pkA, 2, proposeTerms(`{"price":1}`)), m(5, pkB, 3, acceptMsg(propRef(4))),
			m(6, pkA, 3, acceptMsg(propRef(4))), m(7, pkA, 4, ref("confirm", propRef(4))),
			m(8, pkB, 4, declineMsg(`,"code":"human"`)),
		}, Declined},
		{"withdraw signed before A's own confirm", false, []Message{
			m(2, pkB, 1, respond()), m(3, pkB, 2, acceptNoProp), m(4, pkA, 3, acceptNoProp),
			m(5, pkA, 4, withdraw), m(6, pkA, 5, confirmNoProp), m(7, pkB, 5, confirmNoProp),
		}, Withdrawn},
		{"rule 4: accept before own counter", false, []Message{
			m(2, pkB, 1, respond()), m(3, pkB, 2, proposeTerms(`{"price":2}`)),
			m(4, pkA, 3, acceptMsg(propRef(3))), m(5, pkA, 3, proposeCounter(id(3), `"set":{"price":1}`)),
			m(6, pkB, 4, acceptMsg(propRef(3))), m(7, pkA, 5, ref("confirm", propRef(3))),
			m(8, pkB, 5, ref("confirm", propRef(3))),
		}, Confirmed},
		{"duplicate accepts: the first decides matchedAt", false, []Message{
			m(2, pkB, 1, respond()), m(3, pkB, T, acceptNoProp), m(4, pkA, T, acceptNoProp),
			m(5, pkA, T+47*3600, acceptNoProp), m(6, pkA, T+49*3600, confirmNoProp),
			m(7, pkB, T+49*3600, confirmNoProp),
		}, Matched},
	}
}

// TestFoldAnyArrivalOrder: for every arrival order the fold of the full set
// is one state, and every prefix of every order folds.
func TestFoldAnyArrivalOrder(t *testing.T) {
	now := t0 + 60*86400
	for _, fl := range flows(t) {
		t.Run(fl.name, func(t *testing.T) {
			ref := fold(t, fl.msgs, now)
			if ref.State() != fl.want {
				t.Fatalf("state %d, want %d", ref.State(), fl.want)
			}
			permute(fl.msgs, func(order []Message) {
				for k := range order {
					fold(t, order[:k], now) // must not panic
				}
				if s := fold(t, order, now); !reflect.DeepEqual(s, ref) {
					t.Fatalf("order %v: state %d, want %d", ids(order), s.State(), ref.State())
				}
			})
		})
	}
}

// TestFoldConfirmedIsMonotone: for honest flows, once a set folds to
// Confirmed, adding any further message of the flow keeps it Confirmed, so
// a reveal sent on Confirmed is never contradicted by a later arrival.
// Every subset is a prefix of some arrival order.
func TestFoldConfirmedIsMonotone(t *testing.T) {
	now := t0 + 60*86400
	for _, fl := range flows(t) {
		if !fl.honest {
			continue
		}
		n := len(fl.msgs)
		confirmed := make([]bool, 1<<n)
		for set := range confirmed {
			var sub []Message
			for i := range n {
				if set&(1<<i) != 0 {
					sub = append(sub, fl.msgs[i])
				}
			}
			confirmed[set] = fold(t, sub, now).State() == Confirmed
		}
		for set, ok := range confirmed {
			for i := range n {
				if ok && !confirmed[set|1<<i] {
					t.Fatalf("%s: set %b folds Confirmed, adding message %d undoes it", fl.name, set, i+2)
				}
			}
		}
	}
}

// The four arrival-order divergences found in review of 5bcf7dd, each now
// one state on every replica.
func TestFoldReviewDivergences(t *testing.T) {
	now := t0 + 60*86400
	m := func(n int, who string, at int64, c string) Message { return parseMsg(t, n, who, t0+at, c) }
	matched := []Message{m(2, pkB, 1, respond()), m(3, pkB, 1, acceptNoProp), m(4, pkA, 2, acceptNoProp)}

	// 1. A decline signed before the same side's confirm ends the session,
	// even when it arrives first; one signed after it is void.
	before := append(matched[:3:3], m(5, pkA, 3, declineMsg(`,"code":"human"`)), m(6, pkA, 4, confirmNoProp), m(7, pkB, 4, confirmNoProp))
	if s := fold(t, before, now); s.State() != Declined {
		t.Fatalf("cancel before own confirm: state %d", s.State())
	}
	after := append(matched[:3:3], m(5, pkA, 5, declineMsg(`,"code":"human"`)), m(6, pkA, 4, confirmNoProp), m(7, pkB, 4, confirmNoProp))
	if s := fold(t, after, now); s.State() != Confirmed {
		t.Fatalf("cancel after own confirm: state %d", s.State())
	}

	// 2. An in-time decline applies although the local clock is past the
	// deadline; the in-time confirms after it do not.
	deadline := int64(2 + matchedTTL)
	late := append(matched[:3:3], m(5, pkB, 3600, declineMsg(`,"code":"human"`)), m(6, pkA, 3600, confirmNoProp), m(7, pkB, 3601, confirmNoProp))
	if s := fold(t, late, t0+deadline+3600); s.State() != Declined {
		t.Fatalf("in-time decline after local expiry: state %d", s.State())
	}

	// 3. Rule 4: A's accept of P and A's counter of P have one winner, the
	// canonically earlier, whichever arrives first.
	p := []Message{m(2, pkB, 1, respond()), m(3, pkB, 2, proposeTerms(`{"price":2}`)), m(6, pkB, 4, acceptMsg(propRef(3)))}
	acceptFirst := append(p[:3:3], m(4, pkA, 3, acceptMsg(propRef(3))), m(5, pkA, 3, proposeCounter(id(3), `"set":{"price":1}`)))
	if s := fold(t, acceptFirst, now); s.State() != Matched || s.MatchedProposal() != id(3) {
		t.Fatalf("accept before own counter: state %d", s.State())
	}
	counterFirst := append(p[:3:3], m(5, pkA, 3, acceptMsg(propRef(3))), m(4, pkA, 3, proposeCounter(id(3), `"set":{"price":1}`)))
	if s := fold(t, counterFirst, now); s.State() != Proposing {
		t.Fatalf("counter before own accept: state %d", s.State())
	}

	// 4. Duplicate accepts: the canonically first counts, so matchedAt and the
	// deadline are the same on every replica.
	dup := []Message{m(2, pkB, 1, respond()), m(3, pkB, 10, acceptNoProp), m(5, pkA, 10+47*3600, acceptNoProp), m(4, pkA, 10, acceptNoProp)}
	if s := fold(t, dup, now); s.Deadline() != t0+10+matchedTTL {
		t.Fatalf("deadline %d, want the first accept's", s.Deadline())
	}
}

// A cancel signed after its side's first confirm is void even when that
// confirm cannot apply yet at its place in canonical order (the peer's
// accept is signed later: clock skew within MaxClockSkew).
func TestFoldOwnConfirmBeatsLaterCancelUnderSkew(t *testing.T) {
	m := func(n int, who string, at int64, c string) Message { return parseMsg(t, n, who, t0+at, c) }
	base := []Message{m(2, pkB, 1, respond()), m(3, pkA, 40, acceptNoProp), m(4, pkB, 300, acceptNoProp),
		m(5, pkA, 50, confirmNoProp), m(6, pkB, 310, confirmNoProp)}
	for _, cancel := range []string{declineMsg(`,"code":"human"`), withdraw} {
		if s := fold(t, append(base[:5:5], m(7, pkA, 60, cancel)), t0+400); s.State() != Confirmed {
			t.Fatalf("%s after own waiting confirm: state %d", cancel, s.State())
		}
	}
}

// A confirm that never counts does not keep its side from cancelling: here a
// backdated proposal voided the card accepts, so A's withdraw must end it.
func TestFoldVoidConfirmDoesNotBlockCancel(t *testing.T) {
	m := func(n int, who string, at int64, c string) Message { return parseMsg(t, n, who, t0+at, c) }
	msgs := []Message{m(2, pkB, 1, respond()), m(3, pkB, 10, acceptNoProp), m(4, pkA, 11, acceptNoProp),
		m(5, pkA, 12, confirmNoProp), m(6, pkB, 13, confirmNoProp), m(7, pkB, 5, proposeTerms(`{"price":1}`))}
	if s := fold(t, msgs, t0+100); s.State() != Proposing {
		t.Fatalf("backdated proposal: state %d", s.State())
	}
	if s := fold(t, append(msgs, m(8, pkA, 14, withdraw)), t0+100); s.State() != Withdrawn {
		t.Fatalf("withdraw after a confirm that never counts: state %d", s.State())
	}
}

// Fold leaves out messages dated past now+MaxClockSkew until the clock
// reaches them.
func TestFoldFutureDated(t *testing.T) {
	msgs := []Message{parseMsg(t, 2, pkB, t0+1000, respond())}
	if s := fold(t, msgs, t0); s.State() != Open {
		t.Fatalf("future respond folded: state %d", s.State())
	}
	if s := fold(t, msgs, t0+1000); s.State() != Responded {
		t.Fatalf("due respond not folded: state %d", s.State())
	}
}
