package intentcli

import (
	"encoding/json"
	"fmt"
	"strconv"

	"fiatjaf.com/nostr"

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

// myRound is my highest disclosed round; a respond counts as round 0.
func myRound(f SessionFile, meHex string) int {
	last := 0
	for _, ent := range f.Log {
		var ev nostr.Event
		if json.Unmarshal(ent.Event, &ev) != nil || ev.PubKey.Hex() != meHex {
			continue
		}
		var h struct {
			Type  string `json:"type"`
			Round int    `json:"round"`
		}
		if json.Unmarshal(ent.Plain, &h) == nil && h.Type == "disclose" && h.Round > last {
			last = h.Round
		}
	}
	return last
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
		fields[k] = fd.Val
	}
	if err := rec.CheckOutgoing(stage, fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func validAsk(ask []string) error {
	seen := map[string]bool{}
	for _, k := range ask {
		if !social.ValidKey(k) || seen[k] {
			return fmt.Errorf("bad or duplicate ask key %q", k)
		}
		seen[k] = true
	}
	return nil
}

func scenarioOf(rec *intent2.Record) *intent2.Scenario {
	sc, _ := intent2.Lookup(rec.Category, rec.PV)
	return sc
}
