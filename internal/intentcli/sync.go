package intentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"fiatjaf.com/nostr"
	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func syncCmd() *cli.Command {
	return &cli.Command{
		Name:  "sync",
		Usage: "EXPERIMENTAL: fetch session messages, apply them, print per-session state; send pending reveals and pre-approved confirms",
		Flags: append(baseFlags(),
			&cli.Int64Flag{Name: "since", Usage: "Only fetch messages created after this Unix time", Value: 0},
			&cli.IntFlag{Name: "limit", Usage: "Most messages to fetch per query (0: the full history)", Value: 0},
			&cli.IntFlag{Name: "timeout", Usage: "Seconds to wait for each relay", Value: 10},
		),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			now, limit := nowFn(), c.Int("limit")
			timeout := time.Duration(c.Int("timeout")) * time.Second
			filter := MessageFilter(e.meHex, nostr.Timestamp(c.Int64("since")), limit)
			events, failed := fetchFn(ctx, e.relays, filter, timeout)
			// My own sent messages too: one published but never logged (a crash
			// after publish) is recovered from the relays.
			mine := MessageFilter(e.meHex, nostr.Timestamp(c.Int64("since")), limit)
			delete(mine.Tags, "p")
			mine.Authors = []nostr.PubKey{nostr.MustPubKeyFromHex(e.meHex)}
			own, ownFailed := fetchFn(ctx, e.relays, mine, timeout)
			offline := len(failed) > 0 && len(failed) >= len(e.relays)
			truncated := limit > 0 && (len(events) >= limit || len(own) >= limit)
			// A pre-approved confirm needs the whole picture: a decline may be on
			// a relay that did not answer or past --limit.
			since := c.Int64("since")
			ownComplete := since == 0 && !truncated && len(ownFailed) == 0
			touched := map[intent2.Key][]string{} // newly appended message types per session
			skipped := []string{}
			seen, unlogged := map[nostr.ID]bool{}, map[intent2.Key]bool{}
			for _, ev := range append(events, own...) {
				if seen[ev.ID] {
					continue
				}
				seen[ev.ID] = true
				opened, other, err := e.openAny(&ev)
				if err != nil {
					continue // not an intent message for me
				}
				msg, err := intent2.Parse(opened)
				if err == nil {
					var key intent2.Key
					if key, err = e.route(msg, other, ev.PubKey.Hex() == e.meHex); err == nil {
						before := logLen(e.sk, key)
						if err = AppendEvent(e.sk, key, ev, opened.Content, now); err == nil {
							touched[key] = append(touched[key], newTypes(e.sk, key, before)...)
						} else {
							unlogged[key] = true // a message of this session is missing locally
						}
					}
				}
				if err != nil {
					skipped = append(skipped, ev.ID.Hex()+": "+err.Error())
				}
			}
			reports := []map[string]any{}
			for key, newTypes := range touched {
				if len(newTypes) == 0 {
					continue
				}
				if f, sess, err := loadSessionState(e.sk, key); err == nil {
					reports = append(reports, sessionReport(e, key, f, sess, newTypes))
				} else {
					reports = append(reports, map[string]any{"session": sessionName(key), "error": err.Error()})
				}
			}
			sort.Slice(reports, func(i, j int) bool { return fmt.Sprint(reports[i]["session"]) < fmt.Sprint(reports[j]["session"]) })
			// Sweeps over every session: a pre-approved confirm once Matched
			// (01 §4.4), then a pending reveal and the friend effect once
			// Confirmed. One broken session does not stop the others.
			complete := ownComplete && len(failed) == 0
			revealed, confirmed, manual, errs, republished := []string{}, []string{}, []string{}, []string{}, []string{}
			sessions, err := ListSessions(e.sk)
			if err != nil {
				return err
			}
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil {
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				if !offline { // my messages logged but not yet on any relay
					sent, err := e.republish(ctx, key)
					republished = append(republished, sent...)
					if err != nil {
						errs = append(errs, sessionName(key)+": republish: "+err.Error())
					}
				}
				mid, rid, need, err := e.sweep(ctx, key, f, complete && !unlogged[key], !offline && ownComplete)
				if need != "" {
					manual = append(manual, sessionName(key)+": "+need)
				}
				if mid != "" {
					confirmed = append(confirmed, sessionName(key)+" "+mid)
				}
				if rid != "" {
					revealed = append(revealed, sessionName(key))
				}
				if err != nil {
					errs = append(errs, sessionName(key)+": "+err.Error())
				}
			}
			out := map[string]any{"sessions": reports, "revealed": revealed, "confirmed": confirmed, "confirm_needed": manual,
				"failed_relays": append(failed, ownFailed...), "skipped": skipped, "errors": errs, "truncated": truncated,
				"republished": republished}
			if offline { // local effects ran; nothing could be fetched or sent
				return common.NewExitErrorWithData(common.ErrCodeNetwork, fmt.Errorf("every relay failed: %v", failed), out)
			}
			common.Emit(e.jsonMode, out, func() {
				for _, r := range reports {
					fmt.Printf("session %s: state=%s new=%v\n", r["session"], r["state"], r["new"])
				}
				for _, s := range revealed {
					fmt.Printf("reveal sent in %s\n", s)
				}
				for _, s := range confirmed {
					fmt.Printf("pre-approved confirm sent in %s\n", s)
				}
				for _, s := range manual {
					fmt.Printf("no automatic confirm in %s; run `hyphae intent confirm` yourself\n", s)
				}
				for _, s := range append(skipped, errs...) {
					fmt.Printf("problem: %s\n", cleanText(s))
				}
				if truncated {
					fmt.Println("warning: hit --limit; run again with a larger --limit (or 0)")
				}
			})
			return nil
		},
	}
}

// sweep sends the pre-approved confirm of a Matched session when the fetch was
// complete (full history, every relay, no message of it left unlogged), what
// the human saw at accept is unchanged (consentHolds) and no danger or block
// warning exists; otherwise need says why a manual confirm is required.
// Once Confirmed it sends my pending reveal (when my own history was read in
// full, so an unlogged earlier reveal would have been found) and marks the
// peer a friend (a local effect, done even if the reveal fails).
func (e *env) sweep(ctx context.Context, key intent2.Key, f SessionFile, complete, online bool) (mid, rid, need string, err error) {
	f, sess, err := loadSessionState(e.sk, key) // f and sess from one read
	if err != nil {
		return "", "", "", err
	}
	rec, err := recordOf(e.sk, f)
	if err != nil {
		return "", "", "", err
	}
	if preApproved(rec, f, sess) {
		need = autoConfirmBlock(rec, f, sess)
		if need == "" && complete {
			if mid, _, err = e.send(ctx, key, sess, f.Peer, confirmBody(key.Intent, sess.MatchedProposal())); err != nil {
				return "", "", "", err
			}
		}
	}
	if sess.StateAt(nowFn()) != intent2.Confirmed {
		return mid, "", need, nil
	}
	if online {
		rid, _, err = e.maybeReveal(ctx, key, &f, sess, rec)
	}
	return mid, rid, need, errors.Join(err, befriend(e.meHex, f.Peer))
}

func logLen(sk nostr.SecretKey, key intent2.Key) int {
	f, err := LoadSession(sk, key)
	if err != nil {
		return 0
	}
	return len(f.Log)
}

// newTypes lists the message types appended to the session log after before.
func newTypes(sk nostr.SecretKey, key intent2.Key, before int) []string {
	f, err := LoadSession(sk, key)
	if err != nil || len(f.Log) <= before {
		return nil
	}
	var out []string
	for _, ent := range f.Log[before:] {
		var h struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(ent.Plain, &h) == nil {
			out = append(out, h.Type)
		}
	}
	return out
}

// sessionReport renders one session for sync output: state, new message types,
// deterministic match, warnings, current proposal and its CheckTerms over.
func sessionReport(e *env, key intent2.Key, f SessionFile, sess *intent2.Session, newTypes []string) map[string]any {
	rec, err := recordOf(e.sk, f)
	if err != nil {
		return map[string]any{"session": sessionName(key), "error": err.Error()}
	}
	pid, _, by, hasProp := sess.CurrentProposal()
	terms := termsOf(f, sess, scenarioOf(rec))
	var prop map[string]any
	over, terr := intent2.CheckTerms(rec, scenarioOf(rec), terms)
	if hasProp {
		prop = map[string]any{"id": pid, "by_side": by, "terms": terms}
	}
	if over == nil {
		over = []string{}
	}
	r := map[string]any{
		"session": sessionName(key), "state": stateName(sess.StateAt(nowFn())), "new": newTypes,
		"match":    matchMap(matchOf(rec, f, sess, e.meHex)),
		"warnings": warningsFor(rec, f, sess, terms),
		"proposal": prop, "terms_over": over,
	}
	if terr != nil {
		r["terms_error"] = terr.Error()
	}
	return r
}
