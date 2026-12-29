package intent2

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/iDoris-ai/hyphae/internal/social"
)

const expires = t0 + 3600

// harness drives one session with auto-numbered event IDs.
type harness struct {
	t *testing.T
	s *Session
	n int
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	// An unknown scenario ("lab"): the state-machine tests use free-form
	// fields; the dictionary checks are tested in session_dict_test.go.
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"category": `"lab"`, "offer": `{"price":450000,"cur":"cny"}`,
	})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, s: s, n: 1}
}

func (h *harness) msg(author string, at int64, content string) Message {
	h.t.Helper()
	h.n++
	m, err := Parse(env(h.n, author, at, content))
	if err != nil {
		h.t.Fatalf("parse %s: %v", content, err)
	}
	return m
}

// ok applies a message that must be accepted and checks the resulting state.
func (h *harness) ok(author, content string, want State) Message {
	h.t.Helper()
	m := h.msg(author, t0+10, content)
	if err := h.s.apply(m); err != nil {
		h.t.Fatalf("apply %s by %s: %v", content, author[:1], err)
	}
	if got := h.s.State(); got != want {
		h.t.Fatalf("after %s: state %d, want %d", content, got, want)
	}
	return m
}

// bad applies a message that must be rejected with target (nil = any error)
// and leave the state unchanged.
func (h *harness) bad(author string, at int64, content string, target error) {
	h.t.Helper()
	before := h.s.State()
	err := h.s.Apply(h.msg(author, at, content), min(at, expires))
	if err == nil || (target != nil && !errors.Is(err, target)) {
		h.t.Fatalf("apply %s by %s: err %v, want %v", content, author[:1], err, target)
	}
	if got := h.s.State(); got != before {
		h.t.Fatalf("rejected %s changed state %d -> %d", content, before, got)
	}
}

func respond() string {
	return ref("respond", `,"fields":{"k":"v"},"via":"agent"`)
}
func disclose(n int, fields string) string {
	if fields == "" {
		fields = `"k":"v"`
	}
	return ref("disclose", fmt.Sprintf(`,"round":%d,"fields":{%s}`, n, fields))
}
func proposeTerms(terms string) string { return ref("propose", `,"terms":`+terms) }
func proposeCounter(base, extra string) string {
	return ref("propose", `,"base":`+q(base)+","+extra)
}
func acceptMsg(extra string) string  { return ref("accept", extra) }
func declineMsg(extra string) string { return ref("decline", extra) }

var (
	acceptNoProp  = acceptMsg("")
	confirmNoProp = ref("confirm", "")
	withdraw      = ref("withdraw", "")
	reveal        = ref("reveal", `,"fields":{"contact":"wx"}`)
)

func TestNewSession(t *testing.T) {
	m, _ := Parse(env(1, pkA, t0, intentBody(nil)))
	s, err := NewSession(m, pkB, t0)
	if err != nil || s.Key() != (Key{intentID, pkB}) || s.State() != Open {
		t.Fatalf("got %+v, %v", s, err)
	}
	if _, err := NewSession(m, pkA, t0); !errors.Is(err, ErrNotParty) {
		t.Errorf("author as responder: %v", err)
	}
	if _, err := NewSession(m, strings.Repeat("B", 64), t0); err == nil {
		t.Error("non-hex responder accepted")
	}
	acc, _ := Parse(env(2, pkB, t0, acceptNoProp))
	if _, err := NewSession(acc, pkB, t0); err == nil {
		t.Error("session from a non-intent accepted")
	}
	if _, err := NewSession(m, pkB, t0-social.MaxClockSkew-1); !errors.Is(err, ErrTooEarly) {
		t.Errorf("future-dated intent: %v", err)
	}
	// A's view starts with the intent's offer.
	h := newHarness(t)
	if v := h.s.View(0); !EqualValue(v["price"], int64(450000)) || v["cur"] != "cny" {
		t.Errorf("A view not seeded with offer: %v", v)
	}
	if v := h.s.View(1); len(v) != 0 {
		t.Errorf("B view not empty: %v", v)
	}
}

func TestRespond(t *testing.T) {
	h := newHarness(t)
	h.bad(pkA, t0+10, respond(), ErrVoid) // author cannot respond to own intent
	h.bad(pkC, t0+10, respond(), ErrNotParty)
	h.ok(pkB, respond(), Responded)
	h.bad(pkB, t0+10, respond(), ErrVoid) // only once
	if v := h.s.View(1); v["k"] != "v" {
		t.Errorf("respond fields not in B's view: %v", v)
	}
	if c := h.s.Counts(1); c != 1 {
		t.Errorf("B count = %d, want 1", c)
	}
}

func TestOnlyPartiesAndRightIntent(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	for _, c := range []string{disclose(1, ""), acceptNoProp, declineMsg(`,"code":"busy"`), withdraw} {
		h.bad(pkC, t0+10, c, ErrNotParty)
	}
	other := strings.Replace(acceptNoProp, intentID, id(99), 1)
	h.bad(pkA, t0+10, other, ErrWrongIntent)
	h.ok(pkA, acceptNoProp, Responded)
}

func TestDisclosureAlternates(t *testing.T) {
	h := newHarness(t)
	h.bad(pkA, t0+10, disclose(1, ""), ErrRejected) // before respond
	h.ok(pkB, respond(), Responded)
	h.ok(pkA, disclose(1, `"a":1`), Disclosing)
	h.bad(pkA, t0+10, disclose(2, ""), ErrRejected) // B has not sent round 1
	h.bad(pkA, t0+10, disclose(1, ""), ErrVoid)     // repeat of own round
	h.bad(pkB, t0+10, disclose(2, ""), ErrRejected) // skipping round 1
	h.ok(pkB, disclose(1, `"b":2`), Disclosing)
	h.ok(pkB, disclose(2, `"b2":3`), Disclosing) // A has sent round 1
	h.ok(pkA, disclose(2, `"a2":4`), Disclosing)
	h.ok(pkA, disclose(3, `"a3":5`), Disclosing)
	h.ok(pkB, disclose(3, `"b3":6`), Disclosing)
	h.ok(pkB, disclose(4, `"b4":7`), Disclosing)
	h.ok(pkA, disclose(4, `"a4":8`), Disclosing)
	// A changed the value of a key B disclosed earlier? No: views are per side.
	if v := h.s.View(1); v["b"] != int64(2) || v["b4"] != int64(7) {
		t.Errorf("B view: %v", v)
	}
}

func TestChangedClaim(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.bad(pkB, t0+10, ref("respond", `,"fields":{"k":"v2"},"via":"agent"`), ErrVoid) // respond only once
	h.ok(pkA, disclose(1, `"k":"a"`), Disclosing)
	h.ok(pkB, disclose(1, `"k":"b"`), Disclosing)
	h.ok(pkA, disclose(2, `"k":"c"`), Disclosing) // A changed k from a to c
	if ch := h.s.Changed(0); len(ch) != 1 || ch[0] != "k" {
		t.Errorf("A changed = %v, want [k]", ch)
	}
	if ch := h.s.Changed(1); len(ch) != 1 || ch[0] != "k" {
		t.Errorf("B changed = %v, want [k] (respond v -> disclose b)", ch)
	}
	if v := h.s.View(0); v["k"] != "c" || !EqualValue(v["price"], int64(450000)) {
		t.Errorf("A view = %v", v)
	}
}

// parseMsg builds one standalone message with an explicit event number.
func parseMsg(t *testing.T, n int, author string, at int64, content string) Message {
	t.Helper()
	m, err := Parse(env(n, author, at, content))
	if err != nil {
		t.Fatalf("parse %s: %v", content, err)
	}
	return m
}

func newSession(t *testing.T) *Session {
	t.Helper()
	// An unknown scenario ("lab"): the state-machine tests use free-form
	// fields; the dictionary checks are tested in session_dict_test.go.
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"category": `"lab"`, "offer": `{"price":450000,"cur":"cny"}`,
	})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDeclineAllowedAtCap(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.s.counts[1] = MaxMessages                        // white-box: valid play cannot reach 16
	h.bad(pkB, t0+10, disclose(1, ""), ErrVoid)        // still capped: final
	h.bad(pkB, t0+10, acceptNoProp, ErrVoid)           // accept counts toward the cap
	h.ok(pkB, declineMsg(`,"code":"terms"`), Declined) // decline is always allowed
	// ...also from Matched at the cap.
	h2 := newHarness(t)
	h2.ok(pkB, respond(), Responded)
	h2.ok(pkB, acceptNoProp, Responded)
	h2.ok(pkA, acceptNoProp, Matched)
	h2.s.counts[0] = MaxMessages
	h2.ok(pkA, declineMsg(`,"code":"human"`), Declined)
}

func TestAcceptRules(t *testing.T) {
	h := newHarness(t)
	h.bad(pkA, t0+10, acceptNoProp, ErrRejected) // before respond
	h.ok(pkB, respond(), Responded)
	h.bad(pkA, t0+10, acceptMsg(`,"proposal":`+q(id(50))), ErrRejected) // no proposal yet
	h.ok(pkB, acceptNoProp, Responded)                                  // accept the public card
	h.bad(pkB, t0+10, acceptNoProp, ErrVoid)                            // once per side
	h.ok(pkA, acceptNoProp, Matched)                                    // both accepted, no proposal
	if got := h.s.MatchedProposal(); got != "" {
		t.Errorf("matched proposal = %q, want empty", got)
	}
}

func TestDeclineAndWithdraw(t *testing.T) {
	h := newHarness(t)
	h.bad(pkB, t0+10, declineMsg(`,"code":"busy"`), ErrRejected) // before respond
	h.ok(pkB, respond(), Responded)
	h.ok(pkA, declineMsg(`,"code":"terms"`), Declined)
	// decline from Matched (rule 6: a human may still refuse).
	h = newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched)
	h.ok(pkB, declineMsg(`,"code":"human"`), Declined)
	// withdraw: only A, any non-terminal state.
	h = newHarness(t)
	h.ok(pkA, withdraw, Withdrawn)
	h = newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.bad(pkB, t0+10, withdraw, ErrVoid) // only A, ever
	h.ok(pkA, disclose(1, ""), Disclosing)
	h.ok(pkA, withdraw, Withdrawn)
}

func TestTerminalStatesRejectEverything(t *testing.T) {
	setups := map[State]func(h *harness){
		Confirmed: func(h *harness) {
			h.ok(pkB, respond(), Responded)
			h.ok(pkB, acceptNoProp, Responded)
			h.ok(pkA, acceptNoProp, Matched)
			h.ok(pkA, confirmNoProp, Matched)
			h.ok(pkB, confirmNoProp, Confirmed)
		},
		Declined: func(h *harness) {
			h.ok(pkB, respond(), Responded)
			h.ok(pkA, declineMsg(`,"code":"no_fit"`), Declined)
		},
		Withdrawn: func(h *harness) {
			h.ok(pkB, respond(), Responded)
			h.ok(pkA, withdraw, Withdrawn)
		},
	} // Expired is never folded: only StateAt reports it
	for want, setup := range setups {
		h := newHarness(t)
		setup(h)
		if h.s.State() != want || !want.Terminal() {
			t.Fatalf("state %d, want terminal %d", h.s.State(), want)
		}
		msgs := []string{respond(), acceptNoProp, declineMsg(`,"code":"busy"`), withdraw, confirmNoProp}
		if want != Confirmed {
			// Confirmed still accepts reveal and a late disclose (rules 5, 8).
			msgs = append(msgs, reveal, disclose(1, ""))
		}
		for _, c := range msgs {
			for _, who := range []string{pkA, pkB} {
				if err := h.s.apply(h.msg(who, t0+10, c)); !errors.Is(err, ErrTerminal) {
					t.Errorf("state %d: %s by %s: %v", want, c, who[:1], err)
				}
			}
		}
		if h.s.State() != want {
			t.Errorf("state moved from %d to %d", want, h.s.State())
		}
	}
}

func TestMessageCap(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.s.counts[1] = MaxMessages                 // white-box: valid play cannot reach 16
	h.bad(pkB, t0+10, disclose(1, ""), ErrVoid) // final, not queued for retry
	if c := h.s.Counts(1); c != MaxMessages {
		t.Errorf("B count = %d", c)
	}
	// A is unaffected.
	h.ok(pkA, disclose(1, ""), Disclosing)
}

func TestExpiry(t *testing.T) {
	h := newHarness(t)
	m := h.msg(pkB, expires, respond()) // exactly expires_at is still valid
	if err := h.s.apply(m); err != nil || h.s.State() != Responded {
		t.Fatalf("at expires_at: %v, %d", err, h.s.State())
	}
	if h.s.StateAt(expires) != Responded || h.s.StateAt(expires+1) != Expired {
		t.Fatal("StateAt does not report expiry by clock")
	}
	h.bad(pkC, expires+100, acceptNoProp, ErrNotParty) // outsider's late event must not expire
	if err := h.s.Apply(h.msg(pkA, expires+1, acceptNoProp), expires+1); !errors.Is(err, ErrExpired) || h.s.State() != Responded {
		t.Fatalf("late accept: %v, %d", err, h.s.State())
	}
}

// newLongHarness builds a harness whose intent lives 30 days, so the 48h
// Matched deadline is observable before expires_at.
func newLongHarness(t *testing.T) *harness {
	t.Helper()
	m, err := Parse(env(1, pkA, t0, intentBody(map[string]string{
		"category": `"lab"`, "offer": `{"price":450000}`,
		"expires_at": fmt.Sprint(t0 + MaxLifetime),
	})))
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewSession(m, pkB, t0)
	if err != nil {
		t.Fatal(err)
	}
	return &harness{t: t, s: s, n: 1}
}

func TestMatchedExpiry48h(t *testing.T) {
	h := newLongHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkB, acceptNoProp, Responded)
	h.ok(pkA, acceptNoProp, Matched) // applied at t0+10
	now := t0 + 10
	if got := h.s.StateAt(now + matchedTTL); got != Matched {
		t.Fatalf("StateAt at matchedAt+48h = %d, want Matched", got)
	}
	if got := h.s.StateAt(now + matchedTTL + 1); got != Expired {
		t.Fatalf("StateAt past matchedAt+48h = %d, want Expired", got)
	}
	// Signed past the deadline: void on every replica (rule 9); the clock
	// leaves Matched to StateAt, so an in-time confirm could still land.
	if err := h.s.Apply(h.msg(pkA, now+matchedTTL+1, confirmNoProp), now+matchedTTL+1); !errors.Is(err, ErrVoid) || h.s.StateAt(now+matchedTTL+1) != Expired {
		t.Fatalf("confirm past 48h: %v, state %d", err, h.s.State())
	}
}

func TestFutureDatedMessageIsDeferred(t *testing.T) {
	h := newHarness(t)
	m := h.msg(pkB, t0+social.MaxClockSkew+1, respond())
	if err := h.s.Apply(m, t0); !errors.Is(err, ErrTooEarly) || h.s.State() != Open {
		t.Fatalf("future-dated respond: %v, state %d", err, h.s.State())
	}
	if err := h.s.Apply(m, t0+1); err != nil || h.s.State() != Responded {
		t.Fatalf("deferred message must apply once the clock catches up: %v", err)
	}
}

// The local clock never moves the state: a message signed in time applies
// however late it arrives, as on a replica that saw it early. A backdated
// accept after expires_at only reaches a Matched that StateAt reports
// Expired, so nobody can confirm it any more.
func TestSignedTimeDecidesExpiry(t *testing.T) {
	h := newHarness(t)
	h.ok(pkB, respond(), Responded)
	h.ok(pkA, acceptNoProp, Responded)
	late := h.msg(pkB, t0+30, acceptNoProp)
	if err := h.s.Apply(late, expires+1); err != nil || h.s.State() != Matched || h.s.StateAt(expires+1) != Expired {
		t.Fatalf("in-time accept delivered after expiry: %v, state %d", err, h.s.State())
	}
	if err := h.s.Apply(h.msg(pkA, expires+1, confirmNoProp), expires+1); !errors.Is(err, ErrExpired) {
		t.Fatalf("confirm signed after expiry: %v", err)
	}
}

func TestLateSenderTimestampDoesNotExpireSession(t *testing.T) {
	h := newHarness(t)
	late := h.msg(pkB, expires+1, respond())
	if err := h.s.Apply(late, expires-100); !errors.Is(err, ErrExpired) || h.s.State() != Open {
		t.Fatalf("late-dated respond: %v, state %d", err, h.s.State())
	}
	if err := h.s.Apply(h.msg(pkB, expires-99, respond()), expires-99); err != nil || h.s.State() != Responded {
		t.Fatalf("session must still be usable: %v, state %d", err, h.s.State())
	}
}

// apply feeds m with the local clock equal to its created_at.
func (s *Session) apply(m Message) error { return s.Apply(m, m.Envelope.CreatedAt) }
