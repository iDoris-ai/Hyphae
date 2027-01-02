package intentcli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/iDoris-ai/hyphae/internal/social"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func stateName(s intent2.State) string {
	switch s {
	case intent2.Open:
		return "open"
	case intent2.Responded:
		return "responded"
	case intent2.Disclosing:
		return "disclosing"
	case intent2.Proposing:
		return "proposing"
	case intent2.Matched:
		return "matched"
	case intent2.Confirmed:
		return "confirmed"
	case intent2.Declined:
		return "declined"
	case intent2.Withdrawn:
		return "withdrawn"
	case intent2.Expired:
		return "expired"
	}
	return "unknown"
}

// myRound is my highest disclosed round in the applied session; a respond
// counts as round 0. A logged disclose that is pending or void does not count.
func myRound(f SessionFile, meHex string) int {
	last := 0
	for _, plain := range mineApplied(f, meHex, "disclose") {
		var h struct {
			Round int `json:"round"`
		}
		if json.Unmarshal(plain, &h) == nil && h.Round > last {
			last = h.Round
		}
	}
	return last
}

// mineApplied returns the bodies of my logged messages of type typ that the
// replayed session applied. Re-offering an applied event ID is a no-op that
// returns nil; at time 0 any other message fails (ErrTooEarly, ErrVoid, ...)
// before it can change the session.
func mineApplied(f SessionFile, meHex, typ string) []json.RawMessage {
	s, err := Replay(f, nowFn())
	if err != nil {
		return nil
	}
	var out []json.RawMessage
	for _, ent := range f.Log {
		if msg, err := storedMessage(ent); err == nil && msg.Envelope.Author == meHex && msg.Type == typ && s.Apply(msg, 0) == nil {
			out = append(out, ent.Plain)
		}
	}
	return out
}

// stageOf is my current disclosure stage ("r0".."r4").
func stageOf(f SessionFile, meHex string) string { return "r" + strconv.Itoa(myRound(f, meHex)) }

// fieldsFromRecord picks keys out of the record's offer; values always come
// from the record, and the pick must pass CheckOutgoing at stage.
func fieldsFromRecord(rec *intent2.Record, keys []string, stage string) (map[string]any, error) {
	fields := map[string]any{}
	for _, k := range keys {
		if !social.ValidKey(k) {
			return nil, fmt.Errorf("bad field key %q", k)
		}
		fd, ok := rec.Offer[k]
		if !ok {
			return nil, fmt.Errorf("field %q is not in the record", k)
		}
		// inferred fields fail CheckOutgoing below; others must be offer fields of
		// the dictionary: not terms-only (those go out only in a propose), not
		// sensitive, and not reveal-only (those go out only in a reveal)
		if sp, ok := scenarioOf(rec).Fields[k]; fd.Src != "inferred" && (!ok || !sp.Offer || sp.Sensitive || sp.RevealOnly) {
			return nil, fmt.Errorf("field %q is not a sendable key of %s", k, rec.Category)
		}
		fields[k] = fd.Val
	}
	if err := rec.CheckOutgoing(stage, fields); err != nil {
		return nil, err
	}
	return fields, nil
}

// validAsk refuses more than MaxAsk keys, bad or duplicate keys, and (via
// the scenario) keys that are unknown, sensitive or reveal-only: asking for
// them tells the peer what I care about (01 §3.2).
func validAsk(sc *intent2.Scenario, ask []string) error {
	if len(ask) > intent2.MaxAsk {
		return fmt.Errorf("at most %d ask keys", intent2.MaxAsk)
	}
	seen := map[string]bool{}
	for _, k := range ask {
		if !social.ValidKey(k) || seen[k] {
			return fmt.Errorf("bad or duplicate ask key %q", k)
		}
		seen[k] = true
	}
	return sc.CheckAsk(ask)
}

func scenarioOf(rec *intent2.Record) *intent2.Scenario {
	sc, _ := intent2.Lookup(rec.Category, rec.PV)
	return sc
}
