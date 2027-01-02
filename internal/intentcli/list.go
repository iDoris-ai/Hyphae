package intentcli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/urfave/cli/v3"

	"github.com/iDoris-ai/hyphae/internal/common"
	"github.com/iDoris-ai/hyphae/internal/social/intent2"
)

func listCmd() *cli.Command {
	return &cli.Command{
		Name:  "list",
		Usage: "EXPERIMENTAL: list my intent records and sessions",
		Flags: baseFlags(),
		Action: func(ctx context.Context, c *cli.Command) error {
			e, err := openEnv(c)
			if err != nil {
				return err
			}
			records, err := ListRecords(e.sk)
			if err != nil {
				return err
			}
			recs := []map[string]any{}
			for _, rf := range records {
				var head struct {
					Category string `json:"category"`
				}
				r := map[string]any{"iid": rf.IID, "card_id": ""}
				if err := json.Unmarshal(rf.Record, &head); err != nil {
					r["error"] = err.Error()
				}
				r["category"] = head.Category
				if id, err := eventIDOf(rf.Event); err == nil {
					r["card_id"] = id
				} else if len(rf.Event) > 0 {
					r["error"] = err.Error()
				}
				recs = append(recs, r)
			}
			sessions, err := ListSessions(e.sk)
			if err != nil {
				return err
			}
			sess := []map[string]any{}
			for _, f := range sessions {
				id, err := eventIDOf(f.Intent)
				if err != nil {
					sess = append(sess, map[string]any{"id": "", "state": "unreadable", "side": f.Side,
						"peer": npubOf(f.Peer), "updated": f.IntentObservedAt, "error": err.Error()})
					continue
				}
				key := intent2.Key{Intent: id, Responder: f.Responder}
				state := "unreadable"
				updated := f.IntentObservedAt
				entry := map[string]any{}
				if _, s, err := loadSessionState(e.sk, key); err == nil {
					state = stateName(s.StateAt(nowFn()))
				} else {
					entry["error"] = err.Error()
				}
				for _, ent := range f.Log {
					if ent.ObservedAt > updated {
						updated = ent.ObservedAt
					}
				}
				for k, v := range map[string]any{"id": sessionName(key), "state": state, "side": f.Side,
					"peer": npubOf(f.Peer), "updated": updated} {
					entry[k] = v
				}
				sess = append(sess, entry)
			}
			out := map[string]any{"records": recs, "sessions": sess}
			common.Emit(e.jsonMode, out, func() {
				for _, r := range recs {
					fmt.Printf("record %s  category=%s  card=%s%s\n", r["iid"], r["category"], r["card_id"], errSuffix(r))
				}
				for _, s := range sess {
					fmt.Printf("session %v  state=%v side=%v peer=%v updated=%v%s\n",
						s["id"], s["state"], s["side"], s["peer"], s["updated"], errSuffix(s))
				}
			})
			return nil
		},
	}
}

func errSuffix(m map[string]any) string {
	if e, ok := m["error"]; ok {
		return fmt.Sprintf("  error=%v", e)
	}
	return ""
}
